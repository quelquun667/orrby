package tools

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// ffmpeg follows HTTP redirects (up to eight, with no option to stop it), so
// checking the URL it is given is not enough: an allowed host that answers
// 302 would send it anywhere. It therefore reads through a forward proxy of
// this process, on the loopback, for the length of one job. The proxy checks
// every hop against the allow list, whether it is the first request or a
// redirect, and refuses everything else: CONNECT (https), other methods,
// other hosts.
//
// Any local account can read a process's arguments (/proc/<pid>/cmdline), so
// nothing that opens a file is in them:
//   - ffmpeg is given the job's input URL (jobInput): the target with "job"
//     in place of its token. The proxy reads the real target, token
//     included, when it is asked for that URL.
//   - The proxy serves only requests that carry the job's credential, a
//     random secret in the proxy URL (http://job:<secret>@127.0.0.1:<port>).
//     It reaches ffmpeg in its environment (http_proxy), never as
//     -http_proxy. ffmpeg sends it once the proxy has answered 407, then
//     with every request.
//
// The environment (/proc/<pid>/environ) is readable by every process of the
// same account, not only by ffmpeg. With Orrby's local ffmpeg that account
// is Orrby's, which reads the files anyway. In the Tools container every
// program runs as the same user: that is why the container runs one job at
// a time and kills whatever a job left running before the next one starts
// (Config.Sweep). The proxy listens on the container's own loopback, which
// the host's accounts cannot reach at all.

// proxyHeaders are the response headers handed back to ffmpeg; the others,
// hop-by-hop ones included, are dropped.
var proxyHeaders = []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified", "Etag", "Location"}

// proxyUser is the user name of the job's credential; the secret is its
// password.
const proxyUser = "job"

// jobPath stands for the token of a blob URL in the job's input URL. It reads
// as a blob URL in the logs (Redact masks it like a token), but opens nothing
// on the internal listener.
const jobPath = BlobPath + "job"

// jobInput is the URL ffmpeg is given for target (a URL that passed
// checkURL): target with the token of every blob path replaced by "job". A
// URL without a token is given as it is.
func jobInput(target string) (string, error) {
	u, err := url.Parse(blobInText.ReplaceAllLiteralString(target, jobPath))
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

// jobProxy is what the proxy of one job knows.
type jobProxy struct {
	// auth is "job:<secret>", what Proxy-Authorization must carry (Basic).
	auth []byte
	// A request for input reads target; both are canonical, as checkURL
	// writes them. An empty input maps nothing (the proxy's own tests).
	input, target string
	// gate, when not nil, holds every request until it is closed.
	gate <-chan struct{}
	// sourceFailed is set when a request for input got no answer, an error
	// answer (anything but the file, 200, 206 or 416 for a range past its
	// end, and but a redirect, which is followed and checked instead), or a
	// body cut short: Orrby refused the job's file (moved, trashed or
	// changed since the token was issued) or could not read it.
	sourceFailed atomic.Bool
}

// failedRead records a read of the body that ended with an error.
type failedRead struct {
	io.Reader
	failed *atomic.Bool
}

func (f failedRead) Read(p []byte) (int, error) {
	n, err := f.Reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		f.failed.Store(true)
	}
	return n, err
}

// authorized reports whether r carries the job's credential.
func (j *jobProxy) authorized(r *http.Request) bool {
	scheme, enc, ok := strings.Cut(r.Header.Get("Proxy-Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Basic") || len(j.auth) == 0 {
		return false
	}
	got, err := base64.StdEncoding.DecodeString(strings.TrimSpace(enc))
	return err == nil && subtle.ConstantTimeCompare(got, j.auth) == 1
}

// newProxyClient talks to the allowed hosts. It never follows a redirect (the
// 3xx goes back to ffmpeg, which asks the proxy again) and uses no proxy of
// its own.
func newProxyClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			ResponseHeaderTimeout: 10 * time.Second,
			DisableCompression:    true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// proxyHandler is the forward proxy of one job. When j.gate is not nil, it
// answers nothing before the gate is closed: the child's resource limits are
// applied by then, so no byte of the file reaches a child without them.
func (s *Server) proxyHandler(ctx context.Context, client *http.Client, j *jobProxy) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deny := func(status int, msg string) {
			// The target may be a blob URL: its token is never logged. A
			// program can repeat a refusal at will: one line a minute per
			// reason, with the count.
			s.refusals.Warn("proxy:"+msg, "tools proxy refused a request", "method", r.Method, "target", Redact(r.RequestURI), "reason", msg)
			http.Error(w, msg, status)
		}
		if j.gate != nil {
			select {
			case <-j.gate:
			case <-ctx.Done():
				deny(http.StatusServiceUnavailable, "the job ended")
				return
			}
		}
		if !j.authorized(r) {
			if r.Header.Get("Proxy-Authorization") == "" {
				// ffmpeg asks once without it: expected, not a warning.
				s.cfg.Logger.Debug("tools proxy asked for the job's credential", "method", r.Method)
			} else {
				s.refusals.Warn("proxy:credential", "tools proxy refused a request", "method", r.Method, "target", Redact(r.RequestURI), "reason", "a wrong job credential")
			}
			w.Header().Set("Proxy-Authenticate", `Basic realm="orrby-tools-job"`)
			http.Error(w, "the job's credential is required", http.StatusProxyAuthRequired)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			deny(http.StatusMethodNotAllowed, "only GET and HEAD")
			return
		}
		// A proxied request carries an absolute URL; anything else (CONNECT
		// included, which has no scheme) is refused by checkURL.
		target, err := s.checkURL(r.RequestURI)
		if err != nil {
			deny(http.StatusForbidden, "the url is not allowed")
			return
		}
		source := j.input != "" && target == j.input
		if source {
			// The job's input: the real target, token included.
			target = j.target
		}
		out, err := http.NewRequestWithContext(ctx, r.Method, target, http.NoBody) //nolint:gosec // G704: target passed checkURL just above, or is the job's target, which passed it too
		if err != nil {
			deny(http.StatusBadRequest, "bad request")
			return
		}
		for _, h := range []string{"Range", "User-Agent"} {
			if v := r.Header.Get(h); v != "" {
				out.Header.Set(h, v)
			}
		}
		resp, err := client.Do(out) //nolint:gosec // G107: target passed checkURL
		if err != nil {
			if source {
				j.sourceFailed.Store(true)
			}
			deny(http.StatusBadGateway, "the upstream did not answer")
			return
		}
		defer func() { _ = resp.Body.Close() }()
		var body io.Reader = resp.Body
		if source {
			switch {
			case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent ||
				resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
				body = failedRead{resp.Body, &j.sourceFailed}
			case resp.StatusCode >= 300 && resp.StatusCode < 400:
				// A redirect is not a refusal: the program follows it through
				// this proxy, which checks its target, and a target that is
				// not allowed ends as an unreadable file, never tried again.
			default:
				// Recorded before the program sees the answer.
				j.sourceFailed.Store(true)
			}
		}
		for _, h := range proxyHeaders {
			if v := resp.Header.Get(h); v != "" {
				w.Header().Set(h, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		if r.Method != http.MethodHead {
			_, _ = io.Copy(w, body)
		}
	})
}

// startProxy listens on the loopback and serves a proxy with no gate and no
// input URL until stop is called. proxyURL holds its credential.
func (s *Server) startProxy(ctx context.Context) (proxyURL string, stop func(), err error) {
	return s.startJobProxy(ctx, &jobProxy{})
}

// startJobProxy starts the proxy of one job with a new credential, which
// proxyURL holds (http://job:<secret>@127.0.0.1:<port>): the program gets it
// in its environment as http_proxy, never in its arguments.
func (s *Server) startJobProxy(ctx context.Context, j *jobProxy) (proxyURL string, stop func(), err error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", nil, err
	}
	pass := base64.RawURLEncoding.EncodeToString(secret)
	j.auth = []byte(proxyUser + ":" + pass)
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	client := newProxyClient()
	srv := &http.Server{Handler: s.proxyHandler(ctx, client, j), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.cfg.Logger.Error("tools proxy stopped", "error", err.Error())
		}
	}()
	u := url.URL{Scheme: "http", User: url.UserPassword(proxyUser, pass), Host: ln.Addr().String()}
	return u.String(), func() {
		_ = srv.Close()
		client.CloseIdleConnections()
	}, nil
}
