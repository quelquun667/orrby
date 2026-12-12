// Package api wires Orrby's HTTP routes and middlewares.
package api

import (
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"regexp"
	"runtime/debug"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/quelquun667/orrby/internal/tools"
)

// NewRouter returns the HTTP handler without the /api/v1 endpoints: the health
// check, the API's JSON 404s and the built frontend (an fs.FS rooted at its
// build directory). Server.Handler adds the endpoints.
func NewRouter(logger *slog.Logger, frontend fs.FS) http.Handler {
	return newRouter(logger, frontend, nil)
}

func newRouter(logger *slog.Logger, frontend fs.FS, s *Server) http.Handler {
	// #95: Orrby's address is read on each request, never copied here: it
	// changes while Orrby runs (base_url.go).
	base := func() string { return "" }
	var trusted []netip.Prefix
	if s != nil {
		base, trusted = s.baseURL, s.trusted
	}

	// #90: the refusals of checkOrigin, logged one a minute at most for the
	// whole server, on its clock.
	warn := &originWarner{logger: logger, now: time.Now}
	if s != nil {
		warn.now = func() time.Time { return s.now() }
	}

	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(requestLogger(logger))
	r.Use(recoverer(logger))
	r.Use(securityHeaders)
	r.Use(strictTransport(base, trusted))

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})

	r.Route("/api", func(r chi.Router) {
		// #276: the first checks of an API token, before the same-origin
		// check of cookie sessions, which a bearer token skips.
		r.Use(apiAuthorization(base, warn))
		// Unknown API routes answer in JSON, never with the app shell.
		r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusNotFound, "not_found", "No such API endpoint.")
		})
		r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed on this endpoint.")
		})
		if s != nil {
			r.Route("/v1", s.routes)
		}
	})

	// The route of the internal listener (tools.BlobPath) is never served
	// here, whoever asks, a declared proxy included: a 404, not the app.
	r.Handle("/internal", http.NotFoundHandler())
	r.Handle("/internal/*", http.NotFoundHandler())

	// #68: the discovery of the calendar sync (RFC 6764), whatever the
	// method, without a sign-in.
	wellKnown := func(w http.ResponseWriter, _ *http.Request) {
		added := false
		if s != nil && s.addons != nil {
			_, state := s.addons.Route("caldav")
			added = state == AddonRunning || state == AddonInError
		}
		status, location := wellKnownCalDAV(added)
		if location != "" {
			w.Header().Set("Location", location)
			w.WriteHeader(status)
			return
		}
		writeError(w, status, "not_found", "No calendar sync here.")
	}
	r.HandleFunc("/.well-known/caldav", wellKnown)
	r.HandleFunc("/.well-known/caldav/", wellKnown)

	front := frontendHandler(frontend)
	r.Get("/*", front.ServeHTTP)
	r.Head("/*", front.ServeHTTP)
	// The visitor's page of a share or drop link carries the token in its
	// address: the headers of the public link routes (sharelinks.go).
	r.With(linkHeaders).Get("/s/*", front.ServeHTTP)
	r.With(linkHeaders).Head("/s/*", front.ServeHTTP)

	// #279: the loopback of the addons that turn a protocol into API calls.
	if s != nil {
		var h http.Handler = r
		s.loopback.Store(&h)
	}
	return r
}

// wellKnownCalDAV answers /.well-known/caldav (RFC 6764): 301 to the
// calendar sync's address once the caldav addon is added, even in error (a
// path, not a URL: nothing to rewrite behind a proxy), 404 otherwise. Pure.
func wellKnownCalDAV(added bool) (status int, location string) {
	if !added {
		return http.StatusNotFound, ""
	}
	return http.StatusMovedPermanently, calDAVAddonPath + "/"
}

// #276
// apiAuthorization runs the first two checks of the contract on every /api
// request (types.ts, "personal API tokens"): a session cookie and an
// Authorization header together, 400; `Bearer orrby_…` without a cookie
// skips checkOrigin, and only it; any other Authorization (Basic
// included), 401. Without an Authorization header, checkOrigin as before.
// The token itself is read by loadSession (loadAPIToken).
func apiAuthorization(base func() string, warn *originWarner) func(http.Handler) http.Handler {
	origin := checkOrigin(base, warn)
	return func(next http.Handler) http.Handler {
		checked := origin(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			kind := requestAuthKind(r)
			// #279: the drive's address takes a username and an API token
			// in Basic, and nothing else: neither a session cookie nor a
			// bearer token; its 401 carries the Basic challenge.
			if isDAVPath(r.URL.Path) {
				w = davChallenge{w}
				if kind != authBasicToken && kind != authBoth {
					writeError(w, http.StatusUnauthorized, "unauthenticated", "Use your username and an API token as the password.")
					return
				}
			}
			switch kind {
			case authNone:
				checked.ServeHTTP(w, r)
			case authBoth:
				writeError(w, http.StatusBadRequest, "bad_request", "Send a session cookie or an Authorization header, not both.")
			case authBearer, authBasicToken:
				next.ServeHTTP(w, r)
			case authOther:
				writeError(w, http.StatusUnauthorized, "unauthenticated", "Log in to continue.")
			}
		})
	}
}

// requestLogger writes one structured line per request, tagged with the
// request ID. Health checks are logged at debug level to keep logs readable.
func requestLogger(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)

			level := slog.LevelInfo
			if r.URL.Path == "/healthz" {
				level = slog.LevelDebug
			}
			status := ww.Status()
			if status == 0 {
				status = http.StatusOK
			}
			logger.LogAttrs(r.Context(), level, "request",
				slog.String("request_id", middleware.GetReqID(r.Context())),
				slog.String("method", r.Method),
				slog.String("path", redactPath(r.URL.Path)),
				slog.Int("status", status),
				slog.Int("bytes", ww.BytesWritten()),
				slog.Float64("duration_ms", float64(time.Since(start).Microseconds())/1000),
			)
		})
	}
}

// linkTokenInPath is the segment after /s/ or /public/: a share link's
// token, as good as the link to whoever reads it.
var linkTokenInPath = regexp.MustCompile(`(/s/|/public/)[^/?#\s"]+`)

// redactPath is what any log writes of a request's path, or of a text that
// may hold one: a share link's token (after /s/ and /public/) and a job
// token sent here by mistake (tools.Redact) become [redacted].
func redactPath(p string) string {
	return linkTokenInPath.ReplaceAllString(tools.Redact(p), "${1}[redacted]")
}

// recoverer answers 500 to a request whose handler panicked and logs the
// panic, its path and its stack through redactPath, as middleware.Recoverer
// does on its own but without ever writing a token. http.ErrAbortHandler
// is let through, as net/http expects.
func recoverer(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				rvr := recover()
				if rvr == nil {
					return
				}
				if rvr == http.ErrAbortHandler { //nolint:errorlint // a sentinel compared as net/http does
					panic(rvr)
				}
				logger.ErrorContext(r.Context(), "panic",
					slog.String("request_id", middleware.GetReqID(r.Context())),
					slog.String("path", redactPath(r.URL.Path)),
					slog.String("panic", redactPath(fmt.Sprint(rvr))),
					slog.String("stack", redactPath(string(debug.Stack()))))
				if r.Header.Get("Connection") != "Upgrade" {
					w.WriteHeader(http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// securityHeaders sets the headers every response must carry.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		// Stops the browser from resolving the host name of a link ahead of a
		// click: a link in a shared Markdown file would otherwise tell its
		// DNS server that the page was opened.
		h.Set("X-DNS-Prefetch-Control", "off")
		h.Set("Content-Security-Policy", contentSecurityPolicy(nil))
		next.ServeHTTP(w, r)
	})
}
