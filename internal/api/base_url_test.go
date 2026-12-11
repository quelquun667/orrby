package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// #95: Orrby's address, saved in Administration > Security.

func TestEffectiveBase(t *testing.T) {
	for _, c := range []struct{ env, saved, want string }{
		{"", "", ""},
		{"", "https://saved.example", "https://saved.example"},
		{"https://env.example", "", "https://env.example"},
		// ORRBY_BASE_URL wins over the saved address.
		{"https://env.example", "https://saved.example", "https://env.example"},
	} {
		if got := effectiveBase(c.env, c.saved); got != c.want {
			t.Errorf("effectiveBase(%q, %q) = %q, want %q", c.env, c.saved, got, c.want)
		}
	}
}

// reopen starts another server on e's database, as a restart would, with
// ORRBY_BASE_URL set to env; its log goes to logs when not nil.
func reopen(t *testing.T, e *testEnv, env string, logs io.Writer) *testEnv {
	t.Helper()
	if logs == nil {
		logs = io.Discard
	}
	blobs, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Options{Logger: slog.New(slog.NewTextHandler(logs, nil)), DB: e.db, MountsDir: e.mounts,
		PasswordParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, Storage: blobs, UploadDir: t.TempDir(), BaseURL: env})
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	t.Cleanup(srv.Close)
	n := &testEnv{t: t, srv: srv, db: e.db, mounts: e.mounts, clock: e.clock}
	srv.now = func() time.Time { return n.clock }
	n.h = srv.Handler(testFrontend)
	return n
}

func putBase(e *testEnv, admin *http.Cookie, v string, opts ...reqOpt) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.do(http.MethodPut, "/api/v1/admin/base-url", map[string]any{"baseUrl": v}, append([]reqOpt{withCookie(admin)}, opts...)...)
}

func baseLines(e *testEnv) int {
	return e.count(`SELECT count(*) FROM audit_log WHERE action = 'setting.update' AND target_id = 'base_url'`)
}

func savedInTable(e *testEnv) string {
	e.t.Helper()
	var v string
	if err := e.db.QueryRowContext(e.t.Context(), `SELECT coalesce((SELECT value FROM settings WHERE key = 'base_url'), '')`).Scan(&v); err != nil {
		e.t.Fatal(err)
	}
	return v
}

// The contract's test: a PUT, then a write from another origin is refused
// at once, on the same running server (no restart); the command clears it
// and the write is accepted again.
func TestBaseURLChangesTheOriginCheckWithoutRestart(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	ts := httptest.NewServer(e.h)
	t.Cleanup(ts.Close)
	send := func(origin, v string) (int, errorDetail) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"baseUrl": v})
		r, err := http.NewRequestWithContext(t.Context(), http.MethodPut, ts.URL+"/api/v1/admin/base-url", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Origin", origin)
		r.AddCookie(admin)
		resp, err := ts.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var out struct {
			Error errorDetail `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out.Error
	}
	// No address: the page's own origin (its Host) writes.
	if code, _ := send(ts.URL, "http://files.example.org"); code != http.StatusOK {
		t.Fatalf("first PUT = %d", code)
	}
	// The address applies to the next request: the server's own origin is
	// now another address, and its writes are refused.
	code, detail := send(ts.URL, "http://files.example.org")
	if code != http.StatusForbidden || detail.Code != "forbidden" || detail.Reason != reasonCrossOrigin {
		t.Fatalf("a write from %s after the PUT = %d %+v, want 403 cross_origin", ts.URL, code, detail)
	}
	// The address itself writes, whatever Host the request carries.
	if code, _ := send("http://files.example.org", "http://files.example.org"); code != http.StatusOK {
		t.Errorf("a write from the address = %d", code)
	}
	// The command clears it: the page writes again, still no restart.
	old, err := e.srv.ResetBaseURL(t.Context())
	if err != nil || old != "http://files.example.org" {
		t.Fatalf("ResetBaseURL = %q, %v", old, err)
	}
	if code, _ := send(ts.URL, ""); code != http.StatusOK {
		t.Errorf("a write after the reset = %d", code)
	}
	if code, _ := send("http://files.example.org", ""); code != http.StatusForbidden {
		t.Errorf("the old address after the reset = %d, want 403", code)
	}
	// Two lines: the route's (an actor) and the command's (reason command).
	if n := e.count(`SELECT count(*) FROM audit_log WHERE target_id = 'base_url' AND actor_name = 'admin'
		AND json_extract(details, '$.old') = '' AND json_extract(details, '$.new') = 'http://files.example.org'`); n != 1 {
		t.Errorf("the route's line: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE target_id = 'base_url' AND actor_id IS NULL
		AND json_extract(details, '$.reason') = 'command' AND json_extract(details, '$.old') = 'http://files.example.org'
		AND json_extract(details, '$.new') = ''`); n != 1 {
		t.Errorf("the command's line: %d", n)
	}
	// Nothing left to clear: no line, "" answered.
	if old, err := e.srv.ResetBaseURL(t.Context()); err != nil || old != "" {
		t.Errorf("a second reset = %q, %v", old, err)
	}
	if n := baseLines(e); n != 2 {
		t.Errorf("lines = %d, want 2", n)
	}
}

func TestBaseURLValidation(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	for _, v := range []string{"https://files.example.com/orrby", "ftp://files.example.com", "https://alex@files.example.com",
		"https://files.example.com/?a=1", "https://files.example.com/#f", "files.example.com", "https://"} {
		d := wantError(t, putBase(e, admin, v), http.StatusUnprocessableEntity, "validation")
		if d.Fields["baseUrl"] != auth.FieldInvalid {
			t.Errorf("%q: fields %v", v, d.Fields)
		}
	}
	wantError(t, e.do(http.MethodPut, "/api/v1/admin/base-url", map[string]any{}, withCookie(admin)), http.StatusUnprocessableEntity, "validation")
	wantError(t, e.do(http.MethodPut, "/api/v1/admin/base-url", map[string]any{"baseUrl": "https://x.example", "other": 1}, withCookie(admin)),
		http.StatusBadRequest, "bad_request")
	wantError(t, e.do(http.MethodPut, "/api/v1/admin/base-url", "{", withCookie(admin)), http.StatusBadRequest, "bad_request")
	// PATCH /admin/settings does not take it.
	wantError(t, e.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"baseUrl": "https://x.example"}, withCookie(admin)),
		http.StatusUnprocessableEntity, "validation")
	if e.srv.baseURL() != "" || baseLines(e) != 0 || savedInTable(e) != "" {
		t.Fatalf("a refused address was saved: %q", e.srv.baseURL())
	}
	// Normalized: the default port and the final slash go. (http: an
	// https address would make this http session's cookie unreadable.)
	rec := putBase(e, admin, " http://Files.example.com:80/ ")
	wantStatus(t, rec, http.StatusOK)
	got := decodeJSONBody[baseURLJSON](t, rec)
	if got != (baseURLJSON{BaseURL: "http://Files.example.com", BaseURLSaved: "http://Files.example.com"}) {
		t.Errorf("answer = %+v", got)
	}
	if savedInTable(e) != "http://Files.example.com" || baseLines(e) != 1 {
		t.Errorf("table %q, lines %d", savedInTable(e), baseLines(e))
	}
	// https://x:443/ is kept as https://x.
	if norm, err := config.ParseBaseURL("https://x.example:443/"); err != nil || norm != "https://x.example" {
		t.Errorf("ParseBaseURL = %q, %v", norm, err)
	}
	// The same address again, written another way: 200, no write, no line.
	origin := withHeader("Origin", "http://files.example.com")
	wantStatus(t, putBase(e, admin, "http://Files.example.com/", origin), http.StatusOK)
	if baseLines(e) != 1 {
		t.Errorf("lines = %d, want 1", baseLines(e))
	}
	// "" clears it.
	wantStatus(t, putBase(e, admin, "", origin), http.StatusOK)
	if e.srv.baseURL() != "" || savedInTable(e) != "" || baseLines(e) != 2 {
		t.Errorf("after clearing: %q %q %d", e.srv.baseURL(), savedInTable(e), baseLines(e))
	}
}

// The recent confirmation is asked, as for the other sensitive writes.
func TestBaseURLAsksARecentConfirmation(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.clock = e.clock.Add(confirmWindow + time.Minute)
	wantError(t, putBase(e, admin, "https://files.example.com"), http.StatusForbidden, "confirm_required")
	if e.srv.baseURL() != "" || savedInTable(e) != "" {
		t.Error("saved without a recent confirmation")
	}
	// Not an administrator: refused.
	e.clock = e.clock.Add(-confirmWindow - time.Minute)
	e.createUser(admin, "alex", false)
	alex := sessionCookieOf(t, e.login("alex", userPassword, false))
	wantStatus(t, putBase(e, alex, "https://files.example.com"), http.StatusForbidden)
	if e.srv.baseURL() != "" {
		t.Error("saved by a person who is not an administrator")
	}
}

// A failed transaction leaves the address in effect as it was.
func TestBaseURLStoredOnlyAfterTheTransaction(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.exec(`CREATE TRIGGER no_base BEFORE INSERT ON settings WHEN NEW.key = 'base_url' BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	wantStatus(t, putBase(e, admin, "https://files.example.com"), http.StatusInternalServerError)
	if got := e.srv.baseURL(); got != "" {
		t.Fatalf("in effect after a failed transaction: %q", got)
	}
	// The page's own origin still writes.
	wantError(t, putBase(e, admin, "https://files.example.com/x"), http.StatusUnprocessableEntity, "validation")
}

// ORRBY_BASE_URL set: 409, the saved address kept and shown; removed (a
// restart), the saved address applies again.
func TestBaseURLFromEnv(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	wantStatus(t, putBase(e, admin, "https://saved.example"), http.StatusOK)

	env := reopen(t, e, "https://env.example", nil)
	admin = sessionCookieOf(t, env.login("admin", adminPassword, false, withHeader("Origin", "https://env.example")))
	wantError(t, putBase(env, admin, "https://other.example", withHeader("Origin", "https://env.example")), http.StatusConflict, "base_url_from_env")
	wantError(t, putBase(env, admin, "", withHeader("Origin", "https://env.example")), http.StatusConflict, "base_url_from_env")
	if savedInTable(env) != "https://saved.example" {
		t.Errorf("the saved address changed: %q", savedInTable(env))
	}
	rec := env.do(http.MethodGet, "/api/v1/admin/settings", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	got := decodeJSONBody[adminSettingsJSON](t, rec)
	if got.baseURLJSON != (baseURLJSON{BaseURL: "https://env.example", BaseURLSaved: "https://saved.example", BaseURLFromEnv: true}) {
		t.Errorf("settings = %+v", got.baseURLJSON)
	}
	// The command clears the saved one, never the variable.
	if old, err := env.srv.ResetBaseURL(t.Context()); err != nil || old != "https://saved.example" || env.srv.baseURL() != "https://env.example" {
		t.Errorf("reset with the variable = %q, %v, in effect %q", old, err, env.srv.baseURL())
	}

	// Saved again, then the variable removed: the saved one applies.
	e.exec(`INSERT INTO settings (key, value) VALUES ('base_url', 'https://saved.example')`)
	back := reopen(t, e, "", nil)
	if got := back.srv.baseURLState(); got != (baseURLJSON{BaseURL: "https://saved.example", BaseURLSaved: "https://saved.example"}) {
		t.Errorf("after removing the variable: %+v", got)
	}
}

// A value of the table that ParseBaseURL refuses at start is ignored, with a
// warning, and never erased; a valid one is put in its normalized form.
func TestBaseURLInvalidAtStartIgnored(t *testing.T) {
	e := newEnv(t)
	e.exec(`INSERT INTO settings (key, value) VALUES ('base_url', 'https://files.example.com/orrby')`)
	var logs bytes.Buffer
	n := reopen(t, e, "", &logs)
	if got := n.srv.baseURL(); got != "" {
		t.Errorf("an invalid address is in effect: %q", got)
	}
	if !strings.Contains(logs.String(), "base_url ignored") || savedInTable(n) != "https://files.example.com/orrby" {
		t.Errorf("log %q, table %q", logs.String(), savedInTable(n))
	}
	// Writes are checked against the request's host, as without an address.
	wantStatus(t, n.do(http.MethodPost, "/api/v1/setup", setupBody("admin")), http.StatusCreated)

	e.exec(`UPDATE settings SET value = 'https://files.example.com:443/' WHERE key = 'base_url'`)
	logs.Reset()
	n = reopen(t, e, "", &logs)
	if got := n.srv.baseURL(); got != "https://files.example.com" || !strings.Contains(logs.String(), `source=settings`) {
		t.Errorf("in effect %q, log %q", got, logs.String())
	}
}

// Secure cookies and HSTS follow the address from the next request.
func TestBaseURLCookieAndHSTSFollowTheAddress(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	if admin.Secure || strings.HasPrefix(admin.Name, hostPrefix) {
		t.Fatalf("over http without an address: %+v", admin)
	}
	hsts := func() string {
		return e.do(http.MethodGet, "/healthz", nil).Header().Get("Strict-Transport-Security")
	}
	if hsts() != "" {
		t.Fatal("HSTS without https")
	}
	wantStatus(t, putBase(e, admin, "https://files.example.com"), http.StatusOK)
	if hsts() == "" {
		t.Error("no HSTS once the address is https")
	}
	https := withHeader("Origin", "https://files.example.com")
	c := sessionCookieOf(t, e.login("admin", adminPassword, false, https))
	if !c.Secure || !strings.HasPrefix(c.Name, hostPrefix) {
		t.Errorf("an https address: cookie %+v", c)
	}
	// The me answer gives the address.
	rec := e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(c))
	wantStatus(t, rec, http.StatusOK)
	if me := decodeJSONBody[meJSON](t, rec); me.BaseURL != "https://files.example.com" {
		t.Errorf("me.baseUrl = %q", me.BaseURL)
	}
	if _, err := e.srv.ResetBaseURL(t.Context()); err != nil {
		t.Fatal(err)
	}
	if hsts() != "" {
		t.Error("HSTS after the address was cleared")
	}
	c = sessionCookieOf(t, e.login("admin", adminPassword, false))
	if c.Secure || strings.HasPrefix(c.Name, hostPrefix) {
		t.Errorf("after the reset: cookie %+v", c)
	}
	rec = e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(c))
	if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(body, `"baseUrl":""`) {
		t.Errorf("me without an address = %d %s", rec.Code, body)
	}
}

// A sign-in started before the address changed ends with the callback of
// its start (the provider asks for the same one); one started after sends
// the new address.
func TestSSOSignInKeepsTheAddressOfItsStart(t *testing.T) {
	f := &fakeDirectory{}
	f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
		return addon.Identity{Issuer: "https://idp.example", Subject: "sub-9", Nonce: l.Nonce, Username: "noa", Allowed: true,
			AMR: []string{"mfa"}}, nil
	}
	e, _ := newDirEnv(t, f)
	e.srv.storeSavedBase("https://old.example")
	c := ssoStartFor(t, e, "/")
	if f.started.RedirectURL != "https://old.example/api/v1/auth/sso/callback" {
		t.Fatalf("start sent %q", f.started.RedirectURL)
	}
	e.srv.storeSavedBase("https://new.example")
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/callback?code=c&state="+url.QueryEscape(f.started.State), nil, withCookie(c))
	wantStatus(t, rec, http.StatusFound)
	if f.finished.RedirectURL != "https://old.example/api/v1/auth/sso/callback" {
		t.Errorf("the end sent %q, want the address of the start", f.finished.RedirectURL)
	}
	if loc := rec.Header().Get("Location"); loc != "/" {
		t.Errorf("sent to %q", loc)
	}
	ssoStartFor(t, e, "/")
	if f.started.RedirectURL != "https://new.example/api/v1/auth/sso/callback" {
		t.Errorf("a new start sent %q", f.started.RedirectURL)
	}
	// No address: the start says so (config), as before.
	e.srv.storeSavedBase("")
	rec = e.do(http.MethodGet, "/api/v1/auth/sso/start", nil)
	if loc := rec.Header().Get("Location"); loc != "/login?sso=config" {
		t.Errorf("without an address: sent to %q", loc)
	}
}

// A PUT during a flood of requests: no race (go test -race).
func TestBaseURLConcurrentReads(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 25 {
				e.do(http.MethodGet, "/healthz", nil)
				e.do(http.MethodPost, "/api/v1/auth/login", map[string]any{"username": "nobody", "password": "x"},
					withHeader("Origin", "https://files.example.com"))
			}
		})
	}
	for i := range 10 {
		v := ""
		if i%2 == 0 {
			v = "https://files.example.com"
		}
		if _, err := e.srv.writeBaseURL(t.Context(), v, func(_ *store.Queries, _ audit.Event) error { return nil }); err != nil {
			t.Error(err)
		}
	}
	wg.Wait()
	_ = admin
}

// An address saved in a form no browser writes in Origin ("https://x:",
// #95's review) is kept the browser's way: the writes of the address go
// through, the administrator's own included. The same form saved by an
// earlier build is read back the same way at the next start.
func TestBaseURLOriginFormAccepted(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	rec := putBase(e, admin, "https://files.example.com:")
	wantStatus(t, rec, http.StatusOK)
	if got := decodeJSONBody[baseURLJSON](t, rec); got.BaseURL != "https://files.example.com" {
		t.Errorf("answer = %+v", got)
	}
	if savedInTable(e) != "https://files.example.com" {
		t.Errorf("saved %q", savedInTable(e))
	}
	https := withHeader("Origin", "https://files.example.com")
	c := sessionCookieOf(t, e.login("admin", adminPassword, false, https))
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/tokens", map[string]any{"name": "x", "scope": "read"}, withCookie(c), https),
		http.StatusCreated)
	for _, v := range []string{"https://files.example.com:0", "https://files.example.com:65536", "http://[fe80::1%25eth0]:8080"} {
		wantError(t, putBase(e, c, v, https), http.StatusUnprocessableEntity, "validation")
	}
	if savedInTable(e) != "https://files.example.com" {
		t.Errorf("a refused address was saved: %q", savedInTable(e))
	}

	// An existing install: the raw form in the table, as an earlier build
	// saved it.
	if _, err := e.db.ExecContext(t.Context(), `UPDATE settings SET value = 'http://files.example.org:08080' WHERE key = 'base_url'`); err != nil {
		t.Fatal(err)
	}
	n := reopen(t, e, "", nil)
	if got := n.srv.baseURL(); got != "http://files.example.org:8080" {
		t.Fatalf("read back at start: %q", got)
	}
	c = sessionCookieOf(t, n.login("admin", adminPassword, false, withHeader("Origin", "http://files.example.org:8080")))
	if c == nil {
		t.Fatal("no session")
	}
}

// The addons' WebSocket check (SameOrigin) follows the saved address like
// checkOrigin: the address's Origin is taken, the local network's is not,
// and once the command clears it the local network's is taken again.
func TestBaseURLWebSocketFollowsTheAddress(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	upgrade := func(origin string) bool {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://192.168.1.5:8080/api/v1/addons/notes/ws", nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Connection", "Upgrade")
		r.Header.Set("Upgrade", "websocket")
		return e.srv.SameOrigin(r)
	}
	const local = "http://192.168.1.5:8080"
	if !upgrade(local) || upgrade("https://files.example.com") {
		t.Fatal("without an address, the request's host decides")
	}
	wantStatus(t, putBase(e, admin, "https://files.example.com"), http.StatusOK)
	if !upgrade("https://files.example.com") {
		t.Error("the address's Origin is refused")
	}
	if upgrade(local) {
		t.Error("the local network's Origin is still taken once an address is saved")
	}
	if _, err := e.srv.ResetBaseURL(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !upgrade(local) || upgrade("https://files.example.com") {
		t.Error("after the reset, the request's host decides again")
	}
}
