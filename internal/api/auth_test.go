package api

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/auth"
)

func TestLogin(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)

	rec := e.login("alex", userPassword, false)
	wantStatus(t, rec, http.StatusOK)
	alex := decodeUser(t, rec)
	if alex.ID != alexID || alex.IsAdmin || alex.LastLoginAt == nil ||
		*alex.LastLoginAt != e.clock.UTC().Format(time.RFC3339) {
		t.Errorf("login user = %+v, want alex with lastLoginAt now", alex)
	}
	cookie := sessionCookieOf(t, rec)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(cookie)), http.StatusOK)

	// Usernames match ignoring case.
	wantStatus(t, e.login("ALEX", userPassword, false), http.StatusOK)

	// Every failure looks the same.
	for _, tc := range [][2]string{
		{"alex", "wrong-password-1"},
		{"nobody", userPassword},
		{"", ""},
	} {
		rec := e.login(tc[0], tc[1], false)
		got := wantError(t, rec, http.StatusUnauthorized, "invalid_credentials")
		if got.Fields != nil || got.Message != "Wrong username or password." {
			t.Errorf("failure for %q = %+v", tc[0], got)
		}
		if len(rec.Result().Cookies()) != 0 {
			t.Errorf("failed login set a cookie")
		}
	}

	// A disabled user cannot log in, even with the right password.
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"disabled": true}, withCookie(admin)), http.StatusOK)
	wantError(t, e.login("alex", userPassword, false), http.StatusUnauthorized, "invalid_credentials")
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"disabled": false}, withCookie(admin)), http.StatusOK)
	wantStatus(t, e.login("alex", userPassword, false), http.StatusOK)

	// A directory user has no password here.
	e.exec("INSERT INTO users (username, source, external_id) VALUES ('sam', 'ldap', 'uid=sam')")
	wantError(t, e.login("sam", "", false), http.StatusUnauthorized, "invalid_credentials")
	wantError(t, e.login("sam", userPassword, false), http.StatusUnauthorized, "invalid_credentials")

	wantError(t, e.do(http.MethodPost, "/api/v1/auth/login", `{"username": 1}`), http.StatusBadRequest, "bad_request")
}

func TestUnknownJSONFields(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/login",
		map[string]any{"username": "admin", "password": adminPassword, "rememberMe": true}),
		http.StatusBadRequest, "bad_request")
	wantError(t, e.do(http.MethodPost, "/api/v1/admin/users",
		map[string]any{"username": "alex", "password": userPassword, "isAdmin": false, "role": "admin"}, withCookie(admin)),
		http.StatusBadRequest, "bad_request")
	wantError(t, e.do(http.MethodPatch, userPath(1), map[string]any{"admin": false}, withCookie(admin)),
		http.StatusBadRequest, "bad_request")
	if n := e.count("SELECT count(*) FROM users"); n != 1 {
		t.Errorf("%d users, want 1", n)
	}
}

func TestLoginRateLimit(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)

	for i := range 5 { // the contract: 5 failures, then 429
		wantError(t, e.login("alex", "wrong-password-"+strconv.Itoa(i), false), http.StatusUnauthorized, "invalid_credentials")
	}
	rec := e.login("alex", "wrong-password-x", false)
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if got := rec.Header().Get("Retry-After"); got != "900" {
		t.Errorf("Retry-After = %q, want 900", got)
	}
	// Even the right password waits, and the case of the username does not help.
	wantError(t, e.login("Alex", userPassword, false), http.StatusTooManyRequests, "rate_limited")

	// Another IP, or another username from the same IP, is not blocked.
	wantStatus(t, e.login("alex", userPassword, false, withRemote("198.51.100.7:4000")), http.StatusOK)
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
	// (The window's end is tested in internal/auth.)
}

func TestLoginRateLimitPerIP(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	for i := range loginMaxPerIP {
		wantStatus(t, e.login("user"+strconv.Itoa(i), "whatever-password", false), http.StatusUnauthorized)
	}
	rec := e.login("admin", adminPassword, false)
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	// The refused attempt did not count against the (IP, username) limit.
	if n := e.srv.loginByUser.Len(); n != loginMaxPerIP {
		t.Errorf("per-user keys = %d, want %d", n, loginMaxPerIP)
	}
}

func TestLoginRateLimitIPv6Prefix(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	// One host picks a new address in its /64 for every attempt.
	limited := 0
	for i := range 200 {
		remote := fmt.Sprintf("[2001:db8:1:2::%x]:4000", i+1)
		rec := e.login("user"+strconv.Itoa(i), "whatever-password", false, withRemote(remote))
		if rec.Code == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited != 200-loginMaxPerIP {
		t.Errorf("%d attempts refused from one /64, want %d", limited, 200-loginMaxPerIP)
	}
	// Another /64 is not blocked; IPv4 clients stay per address.
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("[2001:db8:1:3::1]:4000")), http.StatusOK)
	if got := limitIP("192.0.2.1"); got != "192.0.2.1" {
		t.Errorf("limitIP(IPv4) = %q", got)
	}
}

func TestLoginRateLimitPerUsername(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	limited := 0
	var last *httptest.ResponseRecorder
	for i := range 40 { // 40 unrelated addresses, one failure each
		rec := e.login("alex", "wrong-password-1", false, withRemote(fmt.Sprintf("198.51.%d.%d:4000", i, i+1)))
		if rec.Code == http.StatusTooManyRequests {
			limited++
			last = rec
		}
	}
	if limited != 40-loginMaxPerName || last == nil {
		t.Fatalf("%d attempts refused on one username, want %d", limited, 40-loginMaxPerName)
	}
	wantError(t, last, http.StatusTooManyRequests, "rate_limited")
	if last.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	// Even the right password from a fresh address waits; other users do not.
	wantStatus(t, e.login("alex", userPassword, false, withRemote("203.0.113.50:1")), http.StatusTooManyRequests)
	wantStatus(t, e.login("admin", adminPassword, false, withRemote("203.0.113.50:1")), http.StatusOK)
}

func TestLoginBusy(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	// The hash runs with a request context that is already cancelled.
	e.srv.verifyPassword = func(_ context.Context, password, hash string) (bool, error) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return auth.VerifyPassword(ctx, password, hash)
	}
	rec := e.login("admin", adminPassword, false)
	wantError(t, rec, http.StatusServiceUnavailable, "busy")
	if got := rec.Header().Get("Retry-After"); got != "5" {
		t.Errorf("Retry-After = %q, want 5", got)
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Error("a busy login set a cookie")
	}
	// The attempt did not count against any limit.
	if n := e.srv.loginByUser.Len() + e.srv.loginByIP.Len() + e.srv.loginByName.Len(); n != 0 {
		t.Errorf("%d limiter keys after a busy login, want 0", n)
	}
}

func TestLoginBehindTrustedProxy(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")} })
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	proxy := withRemote("10.0.0.2:5000")

	for range 5 {
		wantStatus(t, e.login("alex", "wrong-password-1", false, proxy, withHeader("X-Forwarded-For", "203.0.113.9")),
			http.StatusUnauthorized)
	}
	wantStatus(t, e.login("alex", userPassword, false, proxy, withHeader("X-Forwarded-For", "203.0.113.9")),
		http.StatusTooManyRequests)
	// A forged left-most hop does not escape the limit.
	wantStatus(t, e.login("alex", userPassword, false, proxy, withHeader("X-Forwarded-For", "1.2.3.4, 203.0.113.9")),
		http.StatusTooManyRequests)
	// Another client behind the proxy is not blocked.
	wantStatus(t, e.login("alex", userPassword, false, proxy, withHeader("X-Forwarded-For", "203.0.113.10")), http.StatusOK)
}

func TestSessionCookie(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()

	rec := e.login("admin", adminPassword, false)
	wantStatus(t, rec, http.StatusOK)
	c := sessionCookieOf(t, rec)
	raw := rec.Header().Get("Set-Cookie")
	if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Secure ||
		c.MaxAge != 0 || !c.Expires.IsZero() || len(c.Value) != 43 {
		t.Errorf("cookie without remember = %+v (%s), want a browser-session HttpOnly Lax cookie", c, raw)
	}
	if !strings.Contains(raw, "HttpOnly") || !strings.Contains(raw, "SameSite=Lax") {
		t.Errorf("Set-Cookie = %s", raw)
	}
	const newest = "SELECT count(*) FROM sessions WHERE id = (SELECT max(id) FROM sessions) AND expires_at = ?"
	day := e.clock.Add(24 * time.Hour).Unix()
	if n := e.count(newest, day); n != 1 {
		t.Error("the session does not expire in 24 hours")
	}
	// Only the token's hash is stored.
	if n := e.count("SELECT count(*) FROM sessions WHERE token_hash = ?", c.Value); n != 0 {
		t.Error("the raw token is stored")
	}

	rec = e.login("admin", adminPassword, true)
	c = sessionCookieOf(t, rec)
	month := e.clock.Add(30 * 24 * time.Hour)
	if c.MaxAge != 30*24*3600 || !c.Expires.Equal(month) || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie with remember = %+v, want a 30-day persistent cookie", c)
	}
	if n := e.count(newest, month.Unix()); n != 1 {
		t.Error("the remembered session does not expire in 30 days")
	}

	// https base URL: Secure.
	s := newEnv(t, func(o *Options) { o.BaseURL = "https://files.example.com" })
	rec = s.do(http.MethodPost, "/api/v1/setup", setupBody("admin"), withHeader("Origin", "https://files.example.com"))
	if c := sessionCookieOf(t, rec); !c.Secure {
		t.Error("cookie not Secure with an https base URL")
	}
}

func TestHTTPSBehindProxy(t *testing.T) {
	const hsts = "max-age=31536000"
	e := newEnv(t, func(o *Options) { o.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")} })
	e.setupAdmin()
	https := withHeader("X-Forwarded-Proto", "https")
	tests := []struct {
		name   string
		opts   []reqOpt
		secure bool
	}{
		{"plain http", nil, false},
		{"trusted proxy, https", []reqOpt{withRemote("10.0.0.2:5000"), https}, true},
		{"trusted proxy, http", []reqOpt{withRemote("10.0.0.2:5000"), withHeader("X-Forwarded-Proto", "http")}, false},
		{"untrusted peer, https", []reqOpt{withRemote("203.0.113.9:5000"), https}, false},
		{"TLS", []reqOpt{func(r *http.Request) { r.TLS = &tls.ConnectionState{} }}, true},
	}
	for _, tt := range tests {
		rec := e.login("admin", adminPassword, false, tt.opts...)
		wantStatus(t, rec, http.StatusOK)
		// Adapted (#329): over https the cookie is named __Host-orrby_session.
		if c := sessionCookieOf(t, rec); c.Secure != tt.secure || c.Name != cookieName("orrby_session", tt.secure) {
			t.Errorf("%s: cookie %s Secure = %v, want %v", tt.name, c.Name, c.Secure, tt.secure)
		}
		want := ""
		if tt.secure {
			want = hsts
		}
		if got := rec.Header().Get("Strict-Transport-Security"); got != want {
			t.Errorf("%s: HSTS = %q, want %q", tt.name, got, want)
		}
	}

	// An https base URL sends HSTS on every response.
	b := newEnv(t, func(o *Options) { o.BaseURL = "https://files.example.com" })
	for _, target := range []string{"/healthz", "/api/v1/setup/status", "/"} {
		if got := b.do(http.MethodGet, target, nil).Header().Get("Strict-Transport-Security"); got != hsts {
			t.Errorf("https base URL, %s: HSTS = %q, want %q", target, got, hsts)
		}
	}
	if got := e.do(http.MethodGet, "/healthz", nil).Header().Get("Strict-Transport-Security"); got != "" {
		t.Errorf("plain http: HSTS = %q, want none", got)
	}
}

func TestLogoutAndExpiry(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()

	c := sessionCookieOf(t, e.login("admin", adminPassword, false))
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(c)), http.StatusOK)
	rec := e.do(http.MethodPost, "/api/v1/auth/logout", nil, withCookie(c))
	wantStatus(t, rec, http.StatusNoContent)
	if cleared := sessionCookieOf(t, rec); cleared.MaxAge >= 0 || cleared.Value != "" {
		t.Errorf("logout cookie = %+v, want it cleared", cleared)
	}
	wantError(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(c)), http.StatusUnauthorized, "unauthenticated")
	if n := e.count("SELECT count(*) FROM sessions WHERE token_hash = ?", hashOf(c)); n != 0 {
		t.Error("logout left the session")
	}
	// Logging out without a session is fine.
	wantStatus(t, e.do(http.MethodPost, "/api/v1/auth/logout", nil), http.StatusNoContent)
	wantError(t, e.do(http.MethodGet, "/api/v1/auth/me", nil), http.StatusUnauthorized, "unauthenticated")
	wantError(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(&http.Cookie{Name: sessionCookie, Value: "forged"})), //nolint:gosec // a request cookie
		http.StatusUnauthorized, "unauthenticated")

	short := sessionCookieOf(t, e.login("admin", adminPassword, false))
	long := sessionCookieOf(t, e.login("admin", adminPassword, true))
	start := e.clock

	e.clock = start.Add(24*time.Hour - time.Second)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(short)), http.StatusOK)
	e.clock = start.Add(24 * time.Hour)
	wantError(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(short)), http.StatusUnauthorized, "unauthenticated")
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(long)), http.StatusOK)
	e.clock = start.Add(30 * 24 * time.Hour)
	wantError(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(long)), http.StatusUnauthorized, "unauthenticated")

	// The cleanup deletes expired sessions (and only those).
	e.clock = start.Add(24 * time.Hour)
	e.srv.deleteExpiredSessions(t.Context())
	if n := e.count("SELECT count(*) FROM sessions"); n != 1 {
		t.Errorf("%d sessions after cleanup, want 1 (the remembered one)", n)
	}
	// The periodic cleanup returns once its context is done.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	e.srv.CleanSessions(ctx, time.Hour)
}

func TestLoginReplacesOldSession(t *testing.T) {
	e := newEnv(t)
	old := e.setupAdmin()
	rec := e.login("admin", adminPassword, false, withCookie(old))
	wantStatus(t, rec, http.StatusOK)
	fresh := sessionCookieOf(t, rec)
	if fresh.Value == old.Value {
		t.Fatal("the login reused the old token")
	}
	wantError(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(old)), http.StatusUnauthorized, "unauthenticated")
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(fresh)), http.StatusOK)
	if n := e.count("SELECT count(*) FROM sessions"); n != 1 {
		t.Errorf("%d sessions, want 1", n)
	}
	// A failed login leaves the current session alone.
	wantStatus(t, e.login("admin", "wrong-password-1", false, withCookie(fresh)), http.StatusUnauthorized)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(fresh)), http.StatusOK)
}

func TestOriginCheck(t *testing.T) {
	const base = "https://files.example.com"
	e := newEnv(t, func(o *Options) { o.BaseURL = base })
	wantStatus(t, e.do(http.MethodPost, "/api/v1/setup", setupBody("admin"), withHeader("Origin", base)), http.StatusCreated)
	login := map[string]any{"username": "admin", "password": adminPassword}

	for name, opts := range map[string][]reqOpt{
		"no origin":       {withHeader("Origin", "")},
		"foreign origin":  {withHeader("Origin", "https://evil.example")},
		"null origin":     {withHeader("Origin", "null"), withHeader("Referer", base+"/login")},
		"foreign referer": {withHeader("Origin", ""), withHeader("Referer", "https://evil.example/x")},
		"look-alike host": {withHeader("Origin", "https://files.example.com.evil.example")},
		// The base URL is authoritative: a Host that matches the Origin does not help.
		"request host":         nil, // Origin http://example.com, Host example.com
		"request host referer": {withHeader("Origin", ""), withHeader("Referer", testOrigin+"/login")},
		"matching forged host": {withHeader("Origin", "https://evil.example"), func(r *http.Request) { r.Host = "evil.example" }},
	} {
		t.Run(name, func(t *testing.T) {
			wantError(t, e.do(http.MethodPost, "/api/v1/auth/login", login, opts...), http.StatusForbidden, "forbidden")
		})
	}
	for name, opts := range map[string][]reqOpt{
		"base URL":         {withHeader("Origin", base)},
		"base URL referer": {withHeader("Origin", ""), withHeader("Referer", base+"/login?next=/")},
	} {
		t.Run(name, func(t *testing.T) {
			wantStatus(t, e.do(http.MethodPost, "/api/v1/auth/login", login, opts...), http.StatusOK)
		})
	}
	// Every unsafe method, on every API route, is checked.
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		wantError(t, e.do(m, "/api/v1/admin/users/1", nil, withHeader("Origin", "https://evil.example")), http.StatusForbidden, "forbidden")
	}
	// Safe methods are not.
	wantStatus(t, e.do(http.MethodGet, "/api/v1/setup/status", nil, withHeader("Origin", "https://evil.example")), http.StatusOK)

	// Without a base URL, the request's host is the app's origin.
	n := newEnv(t)
	n.setupAdmin()
	for name, opts := range map[string][]reqOpt{
		"same origin":  nil,
		"same referer": {withHeader("Origin", ""), withHeader("Referer", testOrigin+"/login?next=/")},
	} {
		t.Run("no base URL/"+name, func(t *testing.T) {
			wantStatus(t, n.do(http.MethodPost, "/api/v1/auth/login", login, opts...), http.StatusOK)
		})
	}
	for name, opts := range map[string][]reqOpt{
		"foreign origin": {withHeader("Origin", "https://evil.example")},
		"base-like":      {withHeader("Origin", base)},
	} {
		t.Run("no base URL/"+name, func(t *testing.T) {
			wantError(t, n.do(http.MethodPost, "/api/v1/auth/login", login, opts...), http.StatusForbidden, "forbidden")
		})
	}
}

func TestAPIv1UnknownRoutes(t *testing.T) {
	e := newEnv(t)
	wantError(t, e.do(http.MethodGet, "/api/v1/nope", nil), http.StatusNotFound, "not_found")
	wantError(t, e.do(http.MethodDelete, "/api/v1/setup/status", nil), http.StatusMethodNotAllowed, "method_not_allowed")
}
