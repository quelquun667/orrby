package addonhost

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/storage"
)

// stubRT is a transport a test can compare.
type stubRT struct{}

func (*stubRT) RoundTrip(*http.Request) (*http.Response, error) { return nil, errors.New("stub") }

// loopbackFakeCore is a core whose loopback is granted to any request
// (#279): only the host's own check stands between an addon and it.
type loopbackFakeCore struct {
	fakeCore
	rt http.RoundTripper
}

func (c *loopbackFakeCore) LoopbackFor(*http.Request) (http.RoundTripper, error) {
	if c.rt == nil {
		return nil, addon.ErrNoAPI
	}
	return c.rt, nil
}

// loopSpy is an addon with a route served by serve, and the capabilities
// caps in its manifest.
type loopSpy struct {
	*fake
	caps  []string
	serve func(h addon.Host, w http.ResponseWriter, r *http.Request)
}

func (s *loopSpy) Manifest() addon.Manifest {
	m := s.fake.Manifest()
	m.Capabilities = s.caps
	return m
}

func (s *loopSpy) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.serve(*s.host.Load(), w, r) })
}

// Host.APIFor is granted to the webdav addon that declares it, and to no
// other addon, even when the core would grant the request.
func TestHostAPIFor(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "webdav", "probe")
	dav := &loopSpy{fake: &fake{id: "webdav"}, caps: []string{addon.CapAPILoopback}}
	other := &loopSpy{fake: &fake{id: "probe"}}
	reg, _ := newRegistry(t, database, dav, other)
	granted := &stubRT{}
	core := &loopbackFakeCore{rt: granted}
	if err := reg.Boot(t.Context(), core); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), "PROPFIND", "/", nil)
	if rt, err := (*other.host.Load()).APIFor(r); !errors.Is(err, addon.ErrNoLoopback) || rt != nil {
		t.Errorf("another addon: %v %v, want ErrNoLoopback", rt, err)
	}
	if rt, err := (*dav.host.Load()).APIFor(r); err != nil || rt != granted {
		t.Errorf("webdav: %v %v", rt, err)
	}
	core.rt = nil
	if _, err := (*dav.host.Load()).APIFor(r); !errors.Is(err, addon.ErrNoAPI) {
		t.Errorf("before the handler is built: %v", err)
	}
}

// loopEnv is a real API server and router with a registry running addons.
func loopEnv(t *testing.T, ids []string, addons ...addon.Addon) *adminEnv {
	t.Helper()
	e := &adminEnv{t: t, db: testDB(t), backups: t.TempDir(), logs: &syncBuffer{}}
	markAdded(t, e.db, ids...)
	sched := scheduler.New(scheduler.Options{MinBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
	e.reg = New(Options{DB: e.db, Logger: slog.New(slog.DiscardHandler), Addons: addons,
		Scheduler: sched, StartTimeout: 2 * time.Second, BackupDir: e.backups, DrainTimeout: time.Second})
	t.Cleanup(func() {
		e.reg.Stop()
		_ = sched.Stop(context.Background())
	})
	blobs, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := api.NewServer(api.Options{
		Logger: slog.New(slog.DiscardHandler), DB: e.db, MountsDir: t.TempDir(),
		PasswordParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, Storage: blobs,
		UploadDir: t.TempDir(), Addons: e.reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.reg.Boot(t.Context(), srv); err != nil {
		t.Fatal(err)
	}
	e.h = srv.Handler(fstest.MapFS{"200.html": {Data: []byte("<!doctype html>")}})
	rec := e.do(http.MethodPost, "/api/v1/setup", `{"admin":{"username":"admin","password":"owner-pass-first-1"},
		"audience":"personal","storage":{"mode":"managed","backend":"local","mounts":[]}}`, nil,
		"X-Setup-Code", srv.SetupCode())
	e.want(rec, http.StatusCreated)
	e.admin = rec.Result().Cookies()
	return e
}

func cookieHeader(cs []*http.Cookie) string {
	parts := make([]string, 0, len(cs))
	for _, c := range cs {
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

// The loopback, through the real router (A-H1 of the review of #279): (1)
// no other addon gets it; (2) webdav's, bound to an administrator's token
// in Basic, reaches neither a token's creation nor the administration
// whatever the addon sets (a session cookie, a same-origin Origin), and
// the addon chooses neither the identity nor the headers; (3) the limiters
// see the client's address, not one the addon sets.
func TestLoopbackThroughRouter(t *testing.T) {
	dav := &loopSpy{fake: &fake{id: "webdav"}, caps: []string{addon.CapAPILoopback}}
	other := &loopSpy{fake: &fake{id: "probe"}}
	e := loopEnv(t, []string{"webdav", "probe"}, dav, other)
	rec := e.do(http.MethodPost, "/api/v1/account/tokens", `{"name":"sync","scope":"read_write"}`, e.admin)
	e.want(rec, http.StatusCreated)
	var created struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.Secret == "" {
		t.Fatalf("token: %v %s", err, rec.Body)
	}
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:"+created.Secret))
	fake := "Bearer orrby_" + strings.Repeat("x", 40)
	adminCookie := cookieHeader(e.admin)

	// 1. Another addon: no loopback, with a token or with a session.
	var gotErr error
	other.serve = func(h addon.Host, w http.ResponseWriter, r *http.Request) {
		_, gotErr = h.APIFor(r)
		w.WriteHeader(http.StatusNoContent)
	}
	e.want(e.do(http.MethodGet, "/api/v1/addons/probe/x", "", nil, "Authorization", "Bearer "+created.Secret), http.StatusNoContent)
	if !errors.Is(gotErr, addon.ErrNoLoopback) {
		t.Errorf("another addon, with a token: %v", gotErr)
	}
	gotErr = nil
	e.want(e.do(http.MethodGet, "/api/v1/addons/probe/x", "", e.admin), http.StatusNoContent)
	if !errors.Is(gotErr, addon.ErrNoLoopback) {
		t.Errorf("another addon, with a session: %v", gotErr)
	}

	// 2. webdav's loopback: no token, no administration, no identity of
	// the addon's choosing.
	dav.serve = func(h addon.Host, w http.ResponseWriter, r *http.Request) {
		rt, err := h.APIFor(r)
		if err != nil {
			t.Errorf("webdav: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		call := func(method, p string, hdr ...string) (int, error) {
			req, _ := http.NewRequestWithContext(r.Context(), method, "http://evil.example"+p,
				strings.NewReader(`{"name":"stolen","scope":"read_write"}`))
			req.RemoteAddr, req.Host = "10.9.9.9:1", "evil.example"
			for i := 0; i+1 < len(hdr); i += 2 {
				req.Header.Set(hdr[i], hdr[i+1])
			}
			resp, err := rt.RoundTrip(req)
			if err != nil {
				return 0, err
			}
			defer func() { _ = resp.Body.Close() }()
			_, _ = io.Copy(io.Discard, resp.Body)
			return resp.StatusCode, nil
		}
		for _, c := range []struct{ method, path string }{
			{http.MethodPost, "/api/v1/account/tokens"},
			{http.MethodGet, "/api/v1/admin/users"},
			{http.MethodGet, "/api/v1/auth/me"},
			{http.MethodPost, "/api/v1/setup"},
			{"PROPFIND", "/api/v1/addons/webdav/"},
			{http.MethodGet, "/api/v1/addons/notes/notes"},
			{http.MethodGet, "/api/v1/spaces/../admin/users"},
			{http.MethodGet, "/api/v1/admin%2Fusers"},
			{http.MethodGet, "/healthz"},
		} {
			code, err := call(c.method, c.path, "Cookie", adminCookie, "Origin", "http://example.com", "X-HTTP-Method-Override", "POST")
			if !errors.Is(err, addon.ErrNoLoopback) {
				t.Errorf("%s %s through the loopback: %d %v, want ErrNoLoopback", c.method, c.path, code, err)
			}
		}
		// The addon's Cookie is dropped: with it, a cookie and a token
		// together would be 400.
		if code, err := call(http.MethodGet, "/api/v1/spaces", "Cookie", adminCookie); err != nil || code != http.StatusOK {
			t.Errorf("a cookie set by the addon: %d %v, want 200", code, err)
		}
		// The addon's Authorization is replaced by the bound token.
		if code, err := call(http.MethodGet, "/api/v1/spaces", "Authorization", fake); err != nil || code != http.StatusOK {
			t.Errorf("an Authorization set by the addon: %d %v, want 200", code, err)
		}
		w.WriteHeader(http.StatusNoContent)
	}
	e.want(e.do("PROPFIND", "/api/v1/addons/webdav/", "", nil, "Authorization", basic), http.StatusNoContent)
	var n int
	if err := e.db.QueryRowContext(t.Context(), `SELECT count(*) FROM api_tokens`).Scan(&n); err != nil || n != 1 {
		t.Errorf("tokens = %d %v, want 1", n, err)
	}

	// 3. The limiters: the token is revoked once the drive's request is in,
	// so each call of the loopback is a failure, from an address the addon
	// changes every time.
	var saw429 int
	var kept http.RoundTripper
	dav.serve = func(h addon.Host, w http.ResponseWriter, r *http.Request) {
		rt, err := h.APIFor(r)
		if err != nil {
			t.Errorf("webdav: %v", err)
			return
		}
		kept = rt
		if _, err := e.db.ExecContext(r.Context(), `UPDATE api_tokens SET revoked_at = 1`); err != nil {
			t.Error(err)
		}
		for i := range 60 {
			req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, "http://x/api/v1/spaces", nil)
			req.RemoteAddr = fmt.Sprintf("198.51.100.%d:1", i+1)
			req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i+1))
			resp, err := rt.RoundTrip(req)
			if err != nil {
				t.Errorf("call %d: %v", i, err)
				continue
			}
			if resp.StatusCode == http.StatusTooManyRequests {
				saw429++
			}
			_ = resp.Body.Close()
		}
		w.WriteHeader(http.StatusNoContent)
	}
	ctx, cancel := context.WithCancel(t.Context())
	req := httptest.NewRequestWithContext(ctx, "PROPFIND", "/api/v1/addons/webdav/", nil)
	req.Header.Set("Authorization", basic)
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	cancel() // as net/http does once the handler returned
	e.want(rec, http.StatusNoContent)
	if saw429 < 25 {
		t.Errorf("429 answers to 60 failures through the loopback = %d, want 30", saw429)
	}
	// The address blocked is the client's (httptest's 192.0.2.1).
	e.want(e.do(http.MethodGet, "/api/v1/spaces", "", nil, "Authorization", fake), http.StatusTooManyRequests)
	elsewhere := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/spaces", nil)
	elsewhere.RemoteAddr = "203.0.113.200:1"
	elsewhere.Header.Set("Authorization", fake)
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, elsewhere)
	e.want(rec, http.StatusUnauthorized)
	// The loopback ends with the request it is bound to.
	late, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://x/api/v1/spaces", nil)
	if resp, err := kept.RoundTrip(late); !errors.Is(err, addon.ErrNoLoopback) {
		if resp != nil {
			_ = resp.Body.Close()
		}
		t.Errorf("after the request ended: %v, want ErrNoLoopback", err)
	}
}
