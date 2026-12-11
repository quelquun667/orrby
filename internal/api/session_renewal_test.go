package api

// #329: the session that changes what protects its account is renewed (a
// copy of its cookie stops working), the cookies take the __Host- prefix
// over https without signing anyone out, and the JSON answers are never
// stored by a cache.

import (
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/preview"
)

const httpsBase = "https://files.example.com"

// httpsEnv is newEnv with an https base URL: the cookies are Secure.
func httpsEnv(t *testing.T) *testEnv {
	t.Helper()
	return newEnv(t, func(o *Options) { o.BaseURL = httpsBase })
}

// httpsOrigin is the Origin of a write on httpsEnv.
var httpsOrigin = withHeader("Origin", httpsBase)

// httpsSetup sets up httpsEnv's admin and returns its session cookie.
func httpsSetup(t *testing.T, e *testEnv) *http.Cookie {
	t.Helper()
	rec := e.do(http.MethodPost, "/api/v1/setup", setupBody("admin"), httpsOrigin)
	wantStatus(t, rec, http.StatusCreated)
	return sessionCookieOf(t, rec)
}

// httpsUser creates username on httpsEnv.
func httpsUser(t *testing.T, e *testEnv, admin *http.Cookie, username string) {
	t.Helper()
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/users",
		map[string]any{"username": username, "password": userPassword, "isAdmin": false}, withCookie(admin), httpsOrigin),
		http.StatusCreated)
}

// setCookies is every Set-Cookie of rec, by name, the last one of a name
// winning, as in a browser.
func setCookies(rec *httptest.ResponseRecorder) map[string]*http.Cookie {
	m := map[string]*http.Cookie{}
	for _, c := range rec.Result().Cookies() {
		m[c.Name] = c
	}
	return m
}

func sessionExpiry(t *testing.T, e *testEnv, token string) int64 {
	t.Helper()
	var at int64
	if err := e.db.QueryRowContext(t.Context(), `SELECT expires_at FROM sessions WHERE token_hash = ?`,
		auth.HashSessionToken(token)).Scan(&at); err != nil {
		t.Fatalf("session of %q: %v", token, err)
	}
	return at
}

// checkRenewed checks the answer rec of a change made with old: a new
// cookie with the same expiry, never longer; the old cookie refused (401),
// the new one let in.
func checkRenewed(t *testing.T, e *testEnv, rec *httptest.ResponseRecorder, old *http.Cookie, oldExpiry int64, remember bool) *http.Cookie {
	t.Helper()
	renewed := sessionCookieOf(t, rec)
	if renewed.Value == "" || renewed.Value == old.Value || renewed.Name != sessionCookie || !renewed.HttpOnly || renewed.Path != "/" {
		t.Fatalf("renewed cookie %+v (old %q)", renewed, old.Value)
	}
	if got := sessionExpiry(t, e, renewed.Value); got != oldExpiry {
		t.Errorf("renewed session expires at %d, want the old expiry %d", got, oldExpiry)
	}
	left := int(oldExpiry - e.clock.Unix())
	if remember && (renewed.MaxAge != left || !renewed.Expires.Equal(time.Unix(oldExpiry, 0))) {
		t.Errorf("remembered: renewed cookie Max-Age %d, Expires %v; want %d, %v", renewed.MaxAge, renewed.Expires, left, time.Unix(oldExpiry, 0))
	}
	if !remember && (renewed.MaxAge != 0 || !renewed.Expires.IsZero()) {
		t.Errorf("not remembered: renewed cookie %+v, want a browser-session cookie", renewed)
	}
	wantError(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(old)), http.StatusUnauthorized, "unauthenticated")
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(renewed)), http.StatusOK)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, withCookie(renewed)), http.StatusOK)
	return renewed
}

// One's own password change renews the session, with "remember me" and
// without; a request in flight of another browser's session is ended, the
// next request with the new cookie goes through.
func TestRenewalOwnPasswordChange(t *testing.T) {
	for _, remember := range []bool{true, false} {
		t.Run("remember="+strconv.FormatBool(remember), func(t *testing.T) {
			e, _, _, alexID := alexEnv(t)
			mine := sessionCookieOf(t, e.login("alex", userPassword, remember))
			other := sessionCookieOf(t, e.login("alex", userPassword, false))
			expiry := sessionExpiry(t, e, mine.Value)
			e.clock = e.clock.Add(time.Hour) // never lengthened
			// Adapted (#329): a token asks a recent confirmation.
			wantStatus(t, e.do(http.MethodPost, "/api/v1/auth/confirm", map[string]any{"password": userPassword},
				withCookie(other)), http.StatusNoContent)
			held := holdRequest(t, e, http.MethodPost, "/api/v1/account/tokens", map[string]any{"name": "late", "scope": "read_write"}, other)
			rec := e.do(http.MethodPost, "/api/v1/account/password",
				map[string]any{"currentPassword": userPassword, "newPassword": "another-password-2"}, withCookie(mine))
			wantStatus(t, rec, http.StatusNoContent)
			checkRenewed(t, e, rec, mine, expiry, remember)
			wantError(t, held(), http.StatusUnauthorized, "unauthenticated")
			if n := e.count(`SELECT count(*) FROM sessions WHERE user_id = ?`, alexID); n != 1 {
				t.Errorf("%d sessions left, want the renewed one", n)
			}
		})
	}
}

// Turning two-step sign-in on renews the session; another browser's
// request in flight is ended.
func TestRenewalTwoFactorEnable(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	other := sessionCookieOf(t, e.login("alex", userPassword, false))
	old := *alex
	expiry := sessionExpiry(t, e, alex.Value)
	rec := e.do(http.MethodPost, "/api/v1/auth/2fa/setup", map[string]any{"password": userPassword}, withCookie(alex))
	wantStatus(t, rec, http.StatusOK)
	setup := decodeJSONBody[setupJSON](t, rec)
	held := holdRequest(t, e, http.MethodPost, "/api/v1/account/tokens", map[string]any{"name": "late", "scope": "read_write"}, other)
	rec = e.do(http.MethodPost, "/api/v1/auth/2fa/enable", map[string]any{"code": codeAt(t, setup.Secret, e.clock)}, withCookie(alex))
	wantStatus(t, rec, http.StatusOK)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	checkRenewed(t, e, rec, &old, expiry, false)
	wantError(t, held(), http.StatusUnauthorized, "unauthenticated")
	if n := e.count(`SELECT count(*) FROM api_tokens WHERE name = 'late'`); n != 0 {
		t.Errorf("the ended session created %d token(s)", n)
	}
}

// Turning two-step sign-in off renews the session too.
func TestRenewalTwoFactorDisable(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	secret, _ := e.enable(alex) // alex now holds the renewed cookie
	e.clock = e.clock.Add(time.Minute)
	old := *alex
	expiry := sessionExpiry(t, e, alex.Value)
	rec := e.do(http.MethodPost, "/api/v1/auth/2fa/disable",
		map[string]any{"password": userPassword, "code": codeAt(t, secret, e.clock)}, withCookie(alex))
	wantStatus(t, rec, http.StatusNoContent)
	checkRenewed(t, e, rec, &old, expiry, false)
}

// The paths that leave the other sessions alone leave the caller's cookie
// alone too: new recovery codes.
func TestRenewalNotOnRecoveryCodes(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	secret, _ := e.enable(alex)
	e.clock = e.clock.Add(time.Minute)
	rec := e.do(http.MethodPost, "/api/v1/auth/2fa/recovery-codes",
		map[string]any{"password": userPassword, "code": codeAt(t, secret, e.clock)}, withCookie(alex))
	wantStatus(t, rec, http.StatusOK)
	for _, c := range rec.Result().Cookies() {
		if isCookie(c, sessionCookie) {
			t.Errorf("new recovery codes set %v", c)
		}
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex)), http.StatusOK)
}

// Over https the renewed cookie is the __Host- one, and the old name is
// cleared.
func TestRenewalOverHTTPS(t *testing.T) {
	e := httpsEnv(t)
	admin := httpsSetup(t, e)
	httpsUser(t, e, admin, "alex")
	rec := e.login("alex", userPassword, true, httpsOrigin)
	mine := sessionCookieOf(t, rec)
	if mine.Name != hostPrefix+sessionCookie {
		t.Fatalf("login over https set %s", mine.Name)
	}
	// With a stale cookie of the old name, which is cleared (#329: only
	// when the request carries one).
	rec = e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": userPassword, "newPassword": "another-password-2"}, withCookie(mine),
		withCookie(&http.Cookie{Name: sessionCookie, Value: "stale"}), httpsOrigin) //nolint:gosec // a request cookie
	wantStatus(t, rec, http.StatusNoContent)
	got := setCookies(rec)
	renewed := got[hostPrefix+sessionCookie]
	if renewed == nil || renewed.Value == mine.Value || !renewed.Secure || renewed.Path != "/" || renewed.Domain != "" {
		t.Fatalf("renewed %+v", renewed)
	}
	if c := got[sessionCookie]; c == nil || c.MaxAge >= 0 || c.Path != "/" {
		t.Errorf("old name not cleared: %+v", c)
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(mine)), http.StatusUnauthorized)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(renewed)), http.StatusOK)
}

// ---- __Host- names ----

func TestHostCookieNames(t *testing.T) {
	// http: the old names, nothing under __Host-.
	plain := newEnv(t)
	plain.setupAdmin()
	rec := plain.login("admin", adminPassword, false)
	for _, raw := range rec.Header().Values("Set-Cookie") {
		if strings.Contains(raw, hostPrefix) {
			t.Errorf("over http: %s", raw)
		}
	}
	if c := sessionCookieOf(t, rec); c.Name != sessionCookie || c.Secure {
		t.Errorf("over http: %+v", c)
	}
	if c := deviceCookieOf(t, rec); c.Name != deviceCookieName(1) || c.Path != deviceCookiePath {
		t.Errorf("device over http: %+v", c)
	}

	// https: __Host- names, Secure, Path=/, no Domain; the old ones the
	// request carries cleared at their old paths (#329: only those).
	e := httpsEnv(t)
	httpsSetup(t, e)
	stale := func(name string) reqOpt { return withCookie(&http.Cookie{Name: name, Value: "stale"}) } //nolint:gosec // a request cookie
	rec = e.login("admin", adminPassword, false, httpsOrigin, stale(sessionCookie), stale(deviceCookieName(1)))
	wantStatus(t, rec, http.StatusOK)
	got := setCookies(rec)
	for _, name := range []string{sessionCookie, deviceCookieName(1)} {
		c := got[hostPrefix+name]
		if c == nil || c.Value == "" || !c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" {
			t.Errorf("%s over https: %+v", name, c)
		}
	}
	if c := got[hostPrefix+deviceCookieName(1)]; c.SameSite != http.SameSiteStrictMode {
		t.Errorf("device cookie SameSite %v", c.SameSite)
	}
	for name, path := range map[string]string{sessionCookie: "/", deviceCookieName(1): deviceCookiePath} {
		if c := got[name]; c == nil || c.MaxAge >= 0 || c.Path != path || c.Value != "" {
			t.Errorf("old %s not cleared at %s: %+v", name, path, c)
		}
	}

	// Logout clears both names.
	session := got[hostPrefix+sessionCookie]
	rec = e.do(http.MethodPost, "/api/v1/auth/logout", nil, withCookie(session), stale(sessionCookie), httpsOrigin)
	wantStatus(t, rec, http.StatusNoContent)
	got = setCookies(rec)
	for _, name := range []string{hostPrefix + sessionCookie, sessionCookie} {
		if c := got[name]; c == nil || c.MaxAge >= 0 || c.Path != "/" {
			t.Errorf("logout: %s not cleared: %+v", name, c)
		}
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(session)), http.StatusUnauthorized)
}

// The transition: a session cookie under the old name, alone, still signs
// in over https, and is moved under the __Host- name with its expiry.
func TestHostCookieTransition(t *testing.T) {
	e := httpsEnv(t)
	httpsSetup(t, e)
	host := sessionCookieOf(t, e.login("admin", adminPassword, true, httpsOrigin))
	// A session opened before the first start of this version (#329,
	// adoptLegacySession): created_at is the database's clock.
	e.srv.hostCookiesSince = time.Now().Unix() + 3600
	e.clock = e.clock.Add(time.Hour)
	old := &http.Cookie{Name: sessionCookie, Value: host.Value} //nolint:gosec // a request cookie
	rec := e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(old))
	wantStatus(t, rec, http.StatusOK)
	got := setCookies(rec)
	moved := got[hostPrefix+sessionCookie]
	if moved == nil || moved.Value != host.Value || !moved.Secure || moved.Path != "/" ||
		moved.MaxAge != int(rememberSessionTTL.Seconds())-3600 {
		t.Errorf("not moved under __Host-: %+v", moved)
	}
	if c := got[sessionCookie]; c == nil || c.MaxAge >= 0 || c.Path != "/" {
		t.Errorf("old name not cleared: %+v", c)
	}
	// Under the __Host- name, nothing more to move.
	for _, c := range e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(moved)).Result().Cookies() {
		if isCookie(c, sessionCookie) || c.Name == sessionCookie {
			t.Errorf("set again for a __Host- session: %v", c)
		}
	}
	// Over http the old name is the only one: nothing moved.
	p := newEnv(t)
	p.setupAdmin()
	plain := sessionCookieOf(t, p.login("admin", adminPassword, false))
	rec = p.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(plain))
	wantStatus(t, rec, http.StatusOK)
	for _, c := range rec.Result().Cookies() {
		if isCookie(c, sessionCookie) {
			t.Errorf("over http, /auth/me set %v", c)
		}
	}
}

// Over https the __Host- name wins over the old one, and several cookies
// of the old name (one planted by a sibling domain, for a longer path) let
// nobody in.
func TestHostCookiePriority(t *testing.T) {
	e := httpsEnv(t)
	admin := httpsSetup(t, e)
	httpsUser(t, e, admin, "alex")
	alex := sessionCookieOf(t, e.login("alex", userPassword, false, httpsOrigin))
	planted := &http.Cookie{Name: sessionCookie, Value: admin.Value} //nolint:gosec // a request cookie
	who := func(opts ...reqOpt) (int, string) {
		rec := e.do(http.MethodGet, "/api/v1/auth/me", nil, opts...)
		if rec.Code != http.StatusOK {
			return rec.Code, ""
		}
		return rec.Code, decodeAs[meJSON](t, rec).User.Username
	}
	// Both names: __Host- only, the old one first in the header or not.
	if code, name := who(withCookie(planted), withCookie(alex)); name != "alex" {
		t.Errorf("planted old name first: %d %q, want alex", code, name)
	}
	if code, name := who(withCookie(alex), withCookie(planted)); name != "alex" {
		t.Errorf("planted old name last: %d %q, want alex", code, name)
	}
	// A dead __Host- cookie does not fall back on the old name.
	dead := &http.Cookie{Name: hostPrefix + sessionCookie, Value: "forged"} //nolint:gosec // a request cookie
	if code, _ := who(withCookie(dead), withCookie(planted)); code != http.StatusUnauthorized {
		t.Errorf("dead __Host- + old name: %d, want 401", code)
	}
	// Two cookies of the old name, no __Host- one: none wins, none moved.
	mine := &http.Cookie{Name: sessionCookie, Value: alex.Value} //nolint:gosec // a request cookie
	rec := e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(planted), withCookie(mine))
	wantStatus(t, rec, http.StatusUnauthorized)
	if c := setCookies(rec)[hostPrefix+sessionCookie]; c != nil {
		t.Errorf("an old cookie among several moved: %+v", c)
	}
	// Over http, as before: the first one sent.
	p := newEnv(t)
	padmin := p.setupAdmin()
	p.createUser(padmin, "alex", false)
	palex := sessionCookieOf(t, p.login("alex", userPassword, false))
	rec = p.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(palex), withCookie(padmin))
	if wantStatus(t, rec, http.StatusOK); decodeAs[meJSON](t, rec).User.Username != "alex" {
		t.Error("over http, the first session cookie does not count")
	}
}

func TestCookieValuePure(t *testing.T) {
	req := func(cookies ...string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		r.Header.Set("Cookie", strings.Join(cookies, "; "))
		return r
	}
	tests := []struct {
		cookies []string
		secure  bool
		value   string
		legacy  bool
	}{
		{[]string{"orrby_session=a"}, false, "a", false},
		{[]string{"orrby_session=a", "orrby_session=b"}, false, "a", false},
		{[]string{"__Host-orrby_session=h"}, false, "", false},
		{[]string{"__Host-orrby_session=h"}, true, "h", false},
		{[]string{"orrby_session=a", "__Host-orrby_session=h"}, true, "h", false},
		{[]string{"__Host-orrby_session=", "orrby_session=a"}, true, "", false},
		{[]string{"orrby_session=a"}, true, "a", true},
		{[]string{"orrby_session=a", "orrby_session=b"}, true, "", false},
		{[]string{"orrby_session=a", "orrby_session="}, true, "a", true},
		{nil, true, "", false},
	}
	for _, tt := range tests {
		v, legacy := cookieValue(req(tt.cookies...), sessionCookie, tt.secure)
		if v != tt.value || legacy != tt.legacy {
			t.Errorf("%v secure=%v: %q %v, want %q %v", tt.cookies, tt.secure, v, legacy, tt.value, tt.legacy)
		}
	}
	// The device tokens: __Host- ones only once one is sent, over https.
	r := req("orrby_device_7=old", "__Host-orrby_device_7=new")
	if d := deviceTokens(r, 7, true); len(d) != 1 || d[0].token != "new" || d[0].legacy {
		t.Errorf("https, both names: %+v", d)
	}
	if d := deviceTokens(req("orrby_device_7=old", "orrby_device_7=other"), 7, true); len(d) != 2 || !d[0].legacy {
		t.Errorf("https, old name only: %+v", d)
	}
	if d := deviceTokens(r, 7, false); len(d) != 1 || d[0].token != "old" || d[0].legacy {
		t.Errorf("http: %+v", d)
	}
}

// A known device under the old cookie name gets it under the __Host- one
// at the next /auth/me, the old one cleared at its old path.
func TestHostCookieDeviceTransition(t *testing.T) {
	e := httpsEnv(t)
	httpsSetup(t, e)
	rec := e.login("admin", adminPassword, false, httpsOrigin)
	session, device := sessionCookieOf(t, rec), deviceCookieOf(t, rec)
	old := &http.Cookie{Name: deviceCookieName(1), Value: device.Value} //nolint:gosec // a request cookie
	rec = e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(session), withCookie(old))
	wantStatus(t, rec, http.StatusOK)
	got := setCookies(rec)
	if c := got[hostPrefix+deviceCookieName(1)]; c == nil || c.Value != device.Value || c.Path != "/" {
		t.Errorf("device not moved: %+v", c)
	}
	if c := got[deviceCookieName(1)]; c == nil || c.MaxAge >= 0 || c.Path != deviceCookiePath {
		t.Errorf("old device cookie not cleared: %+v", c)
	}
	// Under the __Host- name: nothing set again.
	rec = e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(session), withCookie(device))
	if c := setCookies(rec)[hostPrefix+deviceCookieName(1)]; c != nil {
		t.Errorf("a __Host- device set again: %+v", c)
	}
}

// The SSO cookie over https: __Host-, Path=/, the old one cleared at its old
// path; the callback still takes the old name for one version and clears
// both.
func TestHostCookieSSO(t *testing.T) {
	e, p := ssoFixEnv(t, nil)
	// A stale SSO cookie of the old name, cleared (#329: only when sent).
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil, withCookie(&http.Cookie{Name: ssoCookie, Value: "stale"})) //nolint:gosec // a request cookie
	wantStatus(t, rec, http.StatusFound)
	got := setCookies(rec)
	c := got[hostPrefix+ssoCookie]
	if c == nil || c.Value == "" || !c.Secure || c.Path != "/" || c.Domain != "" {
		t.Fatalf("SSO cookie over https: %+v", c)
	}
	if old := got[ssoCookie]; old == nil || old.MaxAge >= 0 || old.Path != ssoCookiePath {
		t.Errorf("old SSO cookie not cleared: %+v", old)
	}
	code, state := p.Authorize(t, rec.Header().Get("Location"))
	// The old name is never read over https (#329): with both, the
	// __Host- one finishes the sign-in, and the old one is cleared.
	old := &http.Cookie{Name: ssoCookie, Value: "planted"}                                                                                                           //nolint:gosec // a request cookie
	rec = e.do(http.MethodGet, "/api/v1/auth/sso/callback?code="+code+"&state="+state, nil, withCookie(old), withCookie(&http.Cookie{Name: c.Name, Value: c.Value})) //nolint:gosec // a request cookie
	wantStatus(t, rec, http.StatusFound)
	if !hasSession(rec) {
		t.Errorf("the __Host- SSO cookie no longer finishes a sign-in: %s", rec.Header().Get("Location"))
	}
	got = setCookies(rec)
	for name, path := range map[string]string{hostPrefix + ssoCookie: "/", ssoCookie: ssoCookiePath} {
		if c := got[name]; c == nil || c.MaxAge >= 0 || c.Path != path {
			t.Errorf("callback: %s not cleared at %s: %+v", name, path, c)
		}
	}
}

// Over http the SSO cookie keeps its name and narrow path.
func TestHostCookieSSOOverHTTP(t *testing.T) {
	e, _ := ssoFixEnv(t, nil)
	e.srv.envBaseURL = "http://orrby.example"
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil)
	wantStatus(t, rec, http.StatusFound)
	got := setCookies(rec)
	if c := got[ssoCookie]; c == nil || c.Value == "" || c.Secure || c.Path != ssoCookiePath {
		t.Errorf("SSO cookie over http: %+v", c)
	}
	if c := got[hostPrefix+ssoCookie]; c != nil {
		t.Errorf("__Host- over http: %+v", c)
	}
}

// ---- Cache-Control ----

// The JSON answers are never stored; the routes with their own policy keep
// it: files, thumbnails, the SSO button's answer.
func TestJSONNoStore(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.addFile("f1", f.alexSpace, "", "notes.txt", "hello world")
	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "f1"})
	for _, tt := range []struct {
		path string
		code int
	}{
		{"/api/v1/links/" + strconv.FormatInt(l.Link.ID, 10) + "/url", http.StatusOK},
		{"/api/v1/nodes/f1", http.StatusOK},
		{"/api/v1/auth/me", http.StatusOK},
		{"/api/v1/nodes/missing", http.StatusNotFound},
	} {
		rec := f.do(http.MethodGet, tt.path, nil, withCookie(f.alexC))
		wantStatus(t, rec, tt.code)
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control = %q, want no-store", tt.path, got)
		}
	}
	if got := f.do(http.MethodGet, "/api/v1/auth/sso", nil).Header().Get("Cache-Control"); got != "private, max-age=60" {
		t.Errorf("GET /auth/sso: Cache-Control = %q", got)
	}

	p := newPreviewEnv(t)
	p.addImage("png", p.alexSpace, "a.png", testPNG(t, 300, 300, 0xff), preview.PNG)
	p.runJobs()
	for path, want := range map[string]string{
		"/api/v1/nodes/png/content":  "private, no-cache",
		"/api/v1/nodes/png/download": "private, no-cache",
		thumbURL("png", ""):          "private, max-age=" + strconv.Itoa(thumbMaxAge),
	} {
		rec := p.do(http.MethodGet, path, nil, withCookie(p.alexC))
		wantStatus(t, rec, http.StatusOK)
		if got := rec.Header().Get("Cache-Control"); got != want {
			t.Errorf("%s: Cache-Control = %q, want %q", path, got, want)
		}
	}
}

// A real HTTP client with a cookie jar, as the web app's fetch
// (credentials same-origin; the app never reads the HttpOnly cookie): after
// the password change, the jar holds the renewed cookie and stays signed
// in, over http and over https (__Host-).
func TestRenewalCookieJar(t *testing.T) {
	for _, tls := range []bool{false, true} {
		t.Run("tls="+strconv.FormatBool(tls), func(t *testing.T) {
			e, _, _, _ := alexEnv(t)
			ts := httptest.NewUnstartedServer(e.h)
			if tls {
				ts.StartTLS()
			} else {
				ts.Start()
			}
			defer ts.Close()
			jar, err := cookiejar.New(nil)
			if err != nil {
				t.Fatal(err)
			}
			client := ts.Client()
			client.Jar = jar
			call := func(method, path, body string) int {
				t.Helper()
				req, err := http.NewRequestWithContext(t.Context(), method, ts.URL+path, strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Origin", ts.URL)
				req.Header.Set("Content-Type", "application/json")
				res, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				_ = res.Body.Close()
				return res.StatusCode
			}
			if res := call(http.MethodPost, "/api/v1/auth/login", `{"username":"alex","password":"`+userPassword+`","remember":true}`); res != http.StatusOK {
				t.Fatalf("login: %d", res)
			}
			u, _ := url.Parse(ts.URL)
			before := jar.Cookies(u)
			if res := call(http.MethodPost, "/api/v1/account/password", `{"currentPassword":"`+userPassword+`","newPassword":"another-password-2"}`); res != http.StatusNoContent {
				t.Fatalf("password change: %d", res)
			}
			after := jar.Cookies(u)
			name := cookieName(sessionCookie, tls)
			var old, renewed string
			for _, c := range before {
				if c.Name == name {
					old = c.Value
				}
			}
			for _, c := range after {
				if c.Name == name {
					renewed = c.Value
				}
				if tls && c.Name == sessionCookie {
					t.Errorf("the jar keeps a cookie of the old name: %v", c)
				}
			}
			if old == "" || renewed == "" || renewed == old {
				t.Fatalf("jar before %v, after %v", before, after)
			}
			if res := call(http.MethodGet, "/api/v1/auth/me", ""); res != http.StatusOK {
				t.Errorf("signed out after the change: %d", res)
			}
		})
	}
}
