package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/storage"
)

const (
	adminPassword = "admin-password-1"
	userPassword  = "user-password-1"
	testOrigin    = "http://example.com" // httptest requests have Host example.com
)

// testEnv is the real router on a temporary database, with a settable clock.
type testEnv struct {
	t      *testing.T
	srv    *Server
	h      http.Handler
	// origin is the Origin of the writes; "" means testOrigin.
	origin string
	db     *sql.DB
	mounts string
	clock  time.Time
}

func newEnv(t *testing.T, opts ...func(*Options)) *testEnv {
	t.Helper()
	conn := migratedDB(t)
	mounts := t.TempDir()
	for _, d := range []string{"music", "movies"} {
		if err := os.Mkdir(filepath.Join(mounts, d), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	blobs, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatalf("storage.NewLocal() error = %v", err)
	}
	o := Options{
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		DB:             conn,
		MountsDir:      mounts,
		PasswordParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, // fast for tests
		Storage:        blobs,
		UploadDir:      t.TempDir(),
	}
	for _, opt := range opts {
		opt(&o)
	}
	srv, err := NewServer(o)
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	// Before the database closes (cleanups run last registered first).
	t.Cleanup(srv.Close)
	e := &testEnv{t: t, srv: srv, db: conn, mounts: mounts, clock: time.Now().Truncate(time.Second)}
	srv.now = func() time.Time { return e.clock }
	e.h = srv.Handler(testFrontend)
	return e
}

// settle waits for the computations the server's requests left running
// (GET /home, the Storage page): a test changes a field of the server only
// once nothing reads it. No request may run meanwhile.
func settle(srv *Server) { srv.life.wg.Wait() }

type reqOpt func(*http.Request)

func withCookie(c *http.Cookie) reqOpt { return func(r *http.Request) { r.AddCookie(c) } }

// withHeader sets a header, or removes it when v is "".
func withHeader(k, v string) reqOpt {
	return func(r *http.Request) {
		if v == "" {
			r.Header.Del(k)
			return
		}
		r.Header.Set(k, v)
	}
}

func withRemote(addr string) reqOpt { return func(r *http.Request) { r.RemoteAddr = addr } }

// do sends a request. body is JSON-encoded unless it is a string. Unsafe
// requests carry a same-origin Origin header, and setup requests the setup
// code, unless an option removes them.
func (e *testEnv) do(method, target string, body any, opts ...reqOpt) *httptest.ResponseRecorder {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = bytes.NewReader([]byte(b))
	default:
		data, err := json.Marshal(b)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(data)
	}
	r := httptest.NewRequestWithContext(e.t.Context(), method, target, rd)
	if method != http.MethodGet && method != http.MethodHead {
		origin := testOrigin
		if e.origin != "" {
			origin = e.origin
		}
		r.Header.Set("Origin", origin)
	}
	if strings.HasPrefix(target, "/api/v1/setup") {
		r.Header.Set(setupCodeHeader, e.srv.SetupCode())
	}
	for _, opt := range opts {
		opt(r)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	return rec
}

func setupBody(username string) map[string]any {
	return map[string]any{
		"admin":    map[string]any{"username": username, "password": adminPassword},
		"audience": "personal",
		"storage":  map[string]any{"mode": "managed", "backend": "local", "mounts": []any{}},
	}
}

// setupAdmin runs setup with the admin "admin" and returns their cookie.
func (e *testEnv) setupAdmin() *http.Cookie {
	e.t.Helper()
	rec := e.do(http.MethodPost, "/api/v1/setup", setupBody("admin"))
	wantStatus(e.t, rec, http.StatusCreated)
	return sessionCookieOf(e.t, rec)
}

func (e *testEnv) login(username, password string, remember bool, opts ...reqOpt) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.do(http.MethodPost, "/api/v1/auth/login",
		map[string]any{"username": username, "password": password, "remember": remember}, opts...)
}

// createUser creates a user as admin and returns their id.
func (e *testEnv) createUser(admin *http.Cookie, username string, isAdmin bool) int64 {
	e.t.Helper()
	rec := e.do(http.MethodPost, "/api/v1/admin/users",
		map[string]any{"username": username, "password": userPassword, "isAdmin": isAdmin}, withCookie(admin))
	wantStatus(e.t, rec, http.StatusCreated)
	return decodeUser(e.t, rec).ID
}

func (e *testEnv) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRowContext(e.t.Context(), query, args...).Scan(&n); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (e *testEnv) exec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.db.ExecContext(e.t.Context(), query, args...); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
}

func userPath(id int64) string { return "/api/v1/admin/users/" + strconv.FormatInt(id, 10) }

func wantStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d; body %s", rec.Code, want, rec.Body.String())
	}
}

// wantError checks the status and the error code.
func wantError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) errorDetail {
	t.Helper()
	wantStatus(t, rec, status)
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var body errorBody
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if body.Error.Code != code || body.Error.Message == "" {
		t.Fatalf("error = %+v, want code %q and a message", body.Error, code)
	}
	return body.Error
}

func decodeUser(t *testing.T, rec *httptest.ResponseRecorder) userJSON {
	t.Helper()
	var body struct {
		User userJSON `json:"user"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode user: %v", err)
	}
	return body.User
}

// sessionCookieOf is the session cookie rec sets, under either name
// (#329): the last one that sets a value, as in a browser (an old name
// moved under __Host-, then renewed, sets two), else the first deletion.
func sessionCookieOf(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	var set, cleared *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if !isCookie(c, sessionCookie) {
			continue
		}
		if c.MaxAge >= 0 {
			set = c
		} else if cleared == nil {
			cleared = c
		}
	}
	if set != nil {
		return set
	}
	if cleared != nil {
		return cleared
	}
	t.Fatalf("no %s cookie in %v", sessionCookie, rec.Header().Values("Set-Cookie"))
	return nil
}

// keepRenewed gives c the session cookie rec sets with a value, as a
// browser's cookie jar would: a password change or two-step sign-in turned
// on or off renews the session (#329).
func keepRenewed(t *testing.T, c *http.Cookie, rec *httptest.ResponseRecorder) {
	t.Helper()
	for _, set := range rec.Result().Cookies() {
		if isCookie(set, sessionCookie) && set.Value != "" {
			*c = *set // the last one wins
		}
	}
}

// isCookie reports whether c is cookie name under either of its names
// (#329: __Host- over https), and not the deletion of the other name that
// goes with it.
func isCookie(c *http.Cookie, name string) bool {
	switch c.Name {
	case hostPrefix + name:
		return true
	case name:
		return c.MaxAge >= 0 || !c.Secure
	}
	return false
}

// useBaseURL sets ORRBY_BASE_URL on the test server after New ("" unsets
// it), and makes the test client send the Origin that goes with it: the
// origin check reads Orrby's address on each request (#95), so the
// httptest origin would be refused as cross-origin once an address is set.
func (e *testEnv) useBaseURL(base string) {
	e.srv.envBaseURL = base
	e.origin = base
}

