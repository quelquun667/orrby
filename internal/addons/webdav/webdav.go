// Package webdav is the WebDAV addon: Orrby mounted as a drive by Windows,
// macOS and Linux (davfs2), at /api/v1/addons/webdav/, signed in with the
// username and a personal API token as the password, never the account's
// password (owner's decision, 2026-11-25).
//
// It reaches the core only through addon.Host, and does nothing on files by
// itself: every operation is a call of the core's own API through Host.APIFor,
// with the person's token (client.go), so that a drive follows exactly the
// rules of the web app. The root lists the person's spaces; a space is not
// created, renamed nor deleted through the drive; a deletion goes to the
// trash; a MOVE between spaces answers 502 (no move between spaces in v0.6);
// a COPY copies, within a space or to another one, through the quotas.
// It has no table: its locks live in memory (locks.go).
package webdav

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/webdav"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/download"
)

// ID is the WebDAV addon's id: the drive is at /api/v1/addons/webdav/.
const ID = "webdav"

// Addon is the WebDAV addon.
type Addon struct {
	mu    sync.Mutex
	host  addon.Host
	locks *locks
	puts  putSlots

	// PutWindow is the span over which a PUT must keep its minimum rate
	// (putMinRate); zero means putWindow. Tests shorten it.
	PutWindow time.Duration
}

// New returns a WebDAV addon, not started.
func New() *Addon { return &Addon{} }

var (
	_ addon.Addon  = (*Addon)(nil)
	_ addon.Router = (*Addon)(nil)
)

// Manifest describes the WebDAV addon: no table, no task; its locks are
// held in memory while clients use them.
func (a *Addon) Manifest() addon.Manifest {
	return addon.Manifest{
		ID:             ID,
		NameKey:        "addon_webdav_name",
		DescriptionKey: "addon_webdav_description",
		Version:        "0.1.0",
		// The loopback to the core's API (Host.APIFor), granted to this
		// addon only.
		Capabilities: []string{addon.CapAPILoopback},
	}
}

// Migrations: none, the addon has no table.
func (a *Addon) Migrations() fs.FS { return nil }

// Start keeps the host and a fresh lock table.
func (a *Addon) Start(_ context.Context, h addon.Host) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.host, a.locks = h, newLocks()
	return nil
}

// Stop forgets the host and the locks.
func (a *Addon) Stop(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.host, a.locks = nil, nil
	return nil
}

func (a *Addon) running() (addon.Host, *locks, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.host == nil {
		return nil, nil, addon.ErrStopped
	}
	return a.host, a.locks, nil
}

// Handler serves the drive.
func (a *Addon) Handler() http.Handler { return http.HandlerFunc(a.serve) }

// basicToken returns the API token of a request's Basic authentication: the
// core let the request in only with it, and only once it checked the token
// and that the username is its person's (api.loadAPIToken).
func basicToken(r *http.Request) (string, bool) {
	scheme, enc, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return "", false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(enc))
	if err != nil {
		return "", false
	}
	_, token, ok := strings.Cut(string(raw), ":")
	return token, ok && strings.HasPrefix(token, "orrby_")
}

func davError(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func (a *Addon) serve(w http.ResponseWriter, r *http.Request) {
	h, lk, err := a.running()
	if err != nil {
		davError(w, http.StatusServiceUnavailable, "The drive is stopped.\n")
		return
	}
	who, ok := h.Caller(r.Context())
	_, basic := basicToken(r)
	if !ok || !basic {
		w.Header().Set("WWW-Authenticate", `Basic realm="Orrby", charset="UTF-8"`)
		davError(w, http.StatusUnauthorized, "Use your username and an API token as the password.\n")
		return
	}
	p := r.URL.Path
	if p == "" {
		p = "/"
	}

	// TODO(#277): write the drive's changes (PUT, MKCOL, COPY, MOVE,
	// DELETE) to the audit log once it lands; the API calls they make are
	// already the web app's.
	switch r.Method {
	case "PROPFIND":
		depth, ok := propfindDepth(r.Header.Get("Depth"))
		if !ok {
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>` +
				`<D:error xmlns:D="DAV:"><D:propfind-finite-depth/></D:error>`))
			return
		}
		r.Header.Set("Depth", depth)
		r.Body = http.MaxBytesReader(w, r.Body, maxXMLBody)
	case "PROPPATCH", "LOCK":
		r.Body = http.MaxBytesReader(w, r.Body, maxXMLBody)
	case http.MethodOptions:
		w.Header().Set("MS-Author-Via", "DAV")
	}
	dst := ""
	if r.Method == "COPY" || r.Method == "MOVE" {
		d, ok := destination(r.Header.Get("Destination"))
		if !ok {
			davError(w, http.StatusBadGateway, "The destination is not on this drive.\n")
			return
		}
		dst = d
		if r.Method == "MOVE" && !sameSpace(p, dst) {
			// No move between spaces in v0.6 (owner's decision,
			// 2026-11-25): copy, then delete.
			davError(w, http.StatusBadGateway, "Moving between spaces is not possible: copy, then delete.\n")
			return
		}
	}
	if rootRefused(r.Method, p, dst) {
		davError(w, http.StatusForbidden, "Spaces cannot be changed through the drive.\n")
		return
	}

	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		// A file is a download, never a page: the drive's answer comes from
		// the webdav package (http.ServeContent, typed by the extension),
		// and without these a stored x.html would run its script on
		// Orrby's own origin (#329). The core's content route sends the
		// same three (httpfile.Download in the core).
		hd := w.Header()
		hd.Set("Content-Security-Policy", download.DownloadCSP)
		hd.Set("Content-Disposition", download.Attachment(path.Base(p)))
		hd.Set("X-Content-Type-Options", "nosniff")
	}

	size := int64(-1)
	if r.Method == http.MethodPut {
		if r.ContentLength >= 0 && r.Header.Get("Transfer-Encoding") == "" {
			size = r.ContentLength
		}
		// A bounded number of PUTs at once, for the person and for the
		// server: each one may hold a spool file and a reservation.
		if !a.puts.take(int64(who.ID)) {
			w.Header().Set("Retry-After", "10")
			davError(w, http.StatusServiceUnavailable, "Too many files are being sent at once: try again shortly.\n")
			return
		}
		defer a.puts.give(int64(who.ID))
	}
	// The loopback is bound to r: the core sets the person's token, the
	// client's address and headers on every call, never this addon.
	rt, err := h.APIFor(r)
	if err != nil {
		davError(w, http.StatusServiceUnavailable, "The drive cannot reach the files now.\n")
		return
	}
	// The read and write deadlines move forward while the bytes come, as
	// the core's uploads do: a long PUT is not cut by the server's
	// ReadTimeout, an idle one still is.
	window := a.PutWindow
	if window <= 0 {
		window = putWindow
	}
	body := &bodyReader{r: r.Body, rc: http.NewResponseController(w), window: window, minBytes: int64(putMinRate * window.Seconds())}
	dfs := &davFS{
		c:         &client{rt: rt},
		spool:     h.Spool,
		validName: h.ValidName,
		can: func(ctx context.Context, nodeID string, act access.Action) (bool, error) {
			return h.Can(ctx, who.ID, nodeID, act)
		},
		body:    body,
		putSize: size,
		lock:    r.Method == "LOCK",
	}
	if dst != "" && r.Header.Get("Overwrite") != "F" {
		dfs.overwrite = path.Clean("/" + dst)
		if r.Method == "COPY" {
			dfs.source = p
		}
	}
	in := r.Clone(r.Context())
	in.Body = body
	in.URL.Path, in.URL.RawPath = Prefix+p, ""
	sw := &statusWriter{ResponseWriter: w, fs: dfs}
	(&webdav.Handler{
		Prefix:     Prefix,
		FileSystem: dfs,
		LockSystem: lk.of(who.ID),
		Logger: func(req *http.Request, err error) {
			var ae *apiError
			if err != nil && !errors.As(err, &ae) && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission) {
				h.Logger().DebugContext(req.Context(), "webdav", "method", req.Method, "error", err.Error())
			}
		},
	}).ServeHTTP(sw, in)
}

// statusWriter answers a refusal of the API with its own status (davStatus)
// rather than the one the webdav package chose for any error (a full quota
// is 507, not the package's 405 or 404).
// Bounds on the PUTs being written at once (owner's decision, 2026-11-25):
// each may hold a spool file and a reservation of room.
const (
	maxPutsPerPerson = 4
	maxPuts          = 32
)

// putSlots counts the PUTs in progress, per person and in all.
type putSlots struct {
	mu  sync.Mutex
	by  map[int64]int
	all int
}

// take reserves a PUT for the person, false past either bound.
func (s *putSlots) take(person int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.by == nil {
		s.by = map[int64]int{}
	}
	if s.all >= maxPuts || s.by[person] >= maxPutsPerPerson {
		return false
	}
	s.all++
	s.by[person]++
	return true
}

func (s *putSlots) give(person int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.all--
	if s.by[person]--; s.by[person] <= 0 {
		delete(s.by, person)
	}
}

// readIdle is how long a request's body may stay silent: each read pushes
// the read and write deadlines that far (the core's uploads do the same).
const readIdle = 60 * time.Second

// A PUT must also keep a minimum pace (#329): readIdle alone lets a client
// that sends one byte every 50 s hold a place for ever. In each putWindow
// the body must bring putMinRate bytes a second at least, or it is cut
// (the place is freed, the file is not saved). A link slower than 16 KiB/s
// cannot send files through the drive.
const (
	putWindow  = 60 * time.Second
	putMinRate = 16 << 10
)

var errTooSlow = errors.New("the file is arriving too slowly")

// bodyReader is a request's body that moves the connection's deadlines
// forward on each read, and remembers whether it failed before its end.
type bodyReader struct {
	r  io.ReadCloser
	rc *http.ResponseController

	// window and minBytes: at least minBytes must arrive in each window.
	window   time.Duration
	minBytes int64

	mu       sync.Mutex
	err      error
	winStart time.Time
	winGot   int64
}

// pace counts n bytes read now and reports errTooSlow when a window ended
// with fewer than minBytes.
func (b *bodyReader) pace(n int) error {
	if b.window <= 0 {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if b.winStart.IsZero() {
		b.winStart = now
	}
	b.winGot += int64(n)
	if now.Sub(b.winStart) < b.window {
		return nil
	}
	short := b.winGot < b.minBytes
	b.winStart, b.winGot = now, 0
	if short {
		b.err = errTooSlow
		return errTooSlow
	}
	return nil
}

func (b *bodyReader) Read(p []byte) (int, error) {
	if b.rc != nil {
		at := time.Now().Add(readIdle)
		_ = b.rc.SetReadDeadline(at)  // not supported: the server's own timeouts stay
		_ = b.rc.SetWriteDeadline(at) //nolint:errcheck // idem
	}
	n, err := b.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		b.mu.Lock()
		b.err = err
		b.mu.Unlock()
	}
	if err == nil {
		err = b.pace(n)
	}
	return n, err
}

func (b *bodyReader) Close() error { return b.r.Close() }

// failed reports whether the body ended on an error, not at its end.
func (b *bodyReader) failed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.err != nil
}

type statusWriter struct {
	http.ResponseWriter
	fs       *davFS
	replaced bool
}

func (s *statusWriter) WriteHeader(code int) {
	if code >= 400 {
		s.fs.mu.Lock()
		f := s.fs.failure
		s.fs.mu.Unlock()
		if f != nil {
			if st := davStatus(f.Status, f.Code); st != code {
				s.replaced = true
				s.Header().Set("Content-Type", "text/plain; charset=utf-8")
				s.ResponseWriter.WriteHeader(st)
				_, _ = s.ResponseWriter.Write([]byte(http.StatusText(st) + "\n"))
				return
			}
		}
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.replaced {
		return len(b), nil
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }
