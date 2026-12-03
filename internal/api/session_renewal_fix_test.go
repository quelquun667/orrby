package api

// #329, the reviews of its pull request: a copy of the renewed session
// held in flight, the old cookie names over https (planted SSO sign-in,
// sessions opened after the upgrade, an http tab of the same host), the
// API token sent with the __Host- session, a trusted proxy's https, and
// the addons' JSON.

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// thiefHeld holds, with a copy of cookie (the stolen one the renewal is
// there to kill), the creation of an API token named "thief".
func thiefHeld(t *testing.T, e *testEnv, cookie *http.Cookie) func() *httptest.ResponseRecorder {
	t.Helper()
	stolen := &http.Cookie{Name: cookie.Name, Value: cookie.Value} //nolint:gosec // a request cookie
	return holdRequest(t, e, http.MethodPost, "/api/v1/account/tokens", map[string]any{"name": "thief", "scope": "read_write"}, stolen)
}

// checkThiefEnded checks that the held request of the old session ended
// with it, and wrote nothing.
func checkThiefEnded(t *testing.T, e *testEnv, held func() *httptest.ResponseRecorder) {
	t.Helper()
	wantError(t, held(), http.StatusUnauthorized, "unauthenticated")
	if n := e.count(`SELECT count(*) FROM api_tokens WHERE name = 'thief'`); n != 0 {
		t.Errorf("the renewed session's request in flight created %d token(s)", n)
	}
}

// #329, security review of the pull request (finding 1): the renewal ends
// the old session's requests in flight, a copy of the cookie included,
// but the request that makes the change, which goes to its end.
func TestRenewalEndsTheOldSessionInFlight(t *testing.T) {
	t.Run("password", func(t *testing.T) {
		e, _, _, _ := alexEnv(t)
		mine := sessionCookieOf(t, e.login("alex", userPassword, false))
		held := thiefHeld(t, e, mine)
		rec := e.do(http.MethodPost, "/api/v1/account/password",
			map[string]any{"currentPassword": userPassword, "newPassword": "another-password-2"}, withCookie(mine))
		wantStatus(t, rec, http.StatusNoContent)
		checkThiefEnded(t, e, held)
		renewed := sessionCookieOf(t, rec)
		wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(renewed)), http.StatusOK)
	})
	t.Run("2fa enable", func(t *testing.T) {
		e, _, _, alex := newTwoFactorEnv(t)
		rec := e.do(http.MethodPost, "/api/v1/auth/2fa/setup", map[string]any{"password": userPassword}, withCookie(alex))
		wantStatus(t, rec, http.StatusOK)
		setup := decodeJSONBody[setupJSON](t, rec)
		held := thiefHeld(t, e, alex)
		rec = e.do(http.MethodPost, "/api/v1/auth/2fa/enable", map[string]any{"code": codeAt(t, setup.Secret, e.clock)}, withCookie(alex))
		wantStatus(t, rec, http.StatusOK)
		if body := decodeJSONBody[map[string][]string](t, rec); len(body["recoveryCodes"]) == 0 {
			t.Errorf("the change itself did not finish: %v", body)
		}
		checkThiefEnded(t, e, held)
	})
	t.Run("2fa disable", func(t *testing.T) {
		e, _, _, alex := newTwoFactorEnv(t)
		secret, _ := e.enable(alex)
		e.clock = e.clock.Add(time.Minute)
		held := thiefHeld(t, e, alex)
		rec := e.do(http.MethodPost, "/api/v1/auth/2fa/disable",
			map[string]any{"password": userPassword, "code": codeAt(t, secret, e.clock)}, withCookie(alex))
		wantStatus(t, rec, http.StatusNoContent)
		checkThiefEnded(t, e, held)
		if n := e.count(`SELECT count(*) FROM user_totp`); n != 0 {
			t.Errorf("two-step sign-in still on: %d row(s)", n)
		}
	})
}

// #329 (finding 2): over https the SSO sign-in in flight is read under
// the __Host- name only; one planted under the old name (a sibling
// domain, an http page of the network) signs nobody in.
func TestHostCookieSSOOldNameRefused(t *testing.T) {
	e, p := ssoFixEnv(t, nil)
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil)
	wantStatus(t, rec, http.StatusFound)
	c := setCookies(rec)[hostPrefix+ssoCookie]
	code, state := p.Authorize(t, rec.Header().Get("Location"))
	planted := &http.Cookie{Name: ssoCookie, Value: c.Value} //nolint:gosec // a request cookie
	rec = e.do(http.MethodGet, "/api/v1/auth/sso/callback?code="+code+"&state="+state, nil, withCookie(planted))
	if hasSession(rec) {
		t.Errorf("old-name SSO cookie finished a sign-in over https: %s", rec.Header().Get("Location"))
	}
}

func TestCurrentCookieValuePure(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: ssoCookie, Value: "old"}) //nolint:gosec // a request cookie
	if v := currentCookieValue(r, ssoCookie, true); v != "" {
		t.Errorf("https, old name only: %q", v)
	}
	if v := currentCookieValue(r, ssoCookie, false); v != "old" {
		t.Errorf("http: %q", v)
	}
	r.AddCookie(&http.Cookie{Name: hostPrefix + ssoCookie, Value: "new"}) //nolint:gosec // a request cookie
	if v := currentCookieValue(r, ssoCookie, true); v != "new" {
		t.Errorf("https: %q", v)
	}
}

// #329 (finding 3): a session is adopted under __Host- only when it was
// opened before the first start of the version.
func TestAdoptLegacySessionPure(t *testing.T) {
	for _, c := range []struct {
		created, since int64
		want           bool
	}{{99, 100, true}, {100, 100, false}, {101, 100, false}} {
		if got := adoptLegacySession(c.created, c.since); got != c.want {
			t.Errorf("created %d, since %d: %v", c.created, c.since, got)
		}
	}
}

// The first start is kept once, never moved by the next starts.
func TestHostCookiesSinceKeptOnce(t *testing.T) {
	e := newEnv(t)
	first := e.srv.hostCookiesSince
	if first == 0 || first > time.Now().Unix() {
		t.Fatalf("hostCookiesSince = %d", first)
	}
	got, err := recordHostCookiesSince(t.Context(), e.db, first+3600)
	if err != nil || got != first {
		t.Errorf("a later start moved it: %d, %v (want %d)", got, err, first)
	}
	if v := e.count(`SELECT CAST(value AS INTEGER) FROM settings WHERE key = 'host_cookies_since'`); int64(v) != first {
		t.Errorf("settings hold %d, want %d", v, first)
	}
}

// Over https, a session opened after the upgrade (issued under __Host-)
// and sent under the old name, as a sibling domain or a LAN http page
// would plant it, is refused: 401, nothing set.
func TestHostCookieFreshSessionUnderOldNameRefused(t *testing.T) {
	e := httpsEnv(t)
	admin := httpsSetup(t, e)
	httpsUser(t, e, admin, "alex")
	attacker := sessionCookieOf(t, e.login("alex", userPassword, false, httpsOrigin))
	planted := &http.Cookie{Name: sessionCookie, Value: attacker.Value} //nolint:gosec // a request cookie
	rec := e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(planted))
	wantStatus(t, rec, http.StatusUnauthorized)
	if c := setCookies(rec)[hostPrefix+sessionCookie]; c != nil {
		t.Errorf("planted old-name cookie adopted: %+v", c)
	}
}

// #329, integration review (finding 2): the same host in http and https;
// an https answer to a request that did not carry the old cookie leaves
// it alone (the http tab stays signed in), and its device cookie too.
func TestHostCookieHTTPSAnswerKeepsHTTPCookie(t *testing.T) {
	e := httpsEnv(t)
	httpsSetup(t, e)
	rec := e.login("admin", adminPassword, false, httpsOrigin)
	wantStatus(t, rec, http.StatusOK)
	for name := range setCookies(rec) {
		if name == sessionCookie || strings.HasPrefix(name, deviceCookiePrefix) {
			t.Errorf("https login cleared %s, which the request did not carry", name)
		}
	}
}

// #329, integration review (finding 3): over https an API token sent with
// the __Host- session cookie is refused as with the old name.
func TestRequestAuthKindHostCookie(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/recent", nil)
	r.Header.Set("Authorization", "Bearer orrby_"+strings.Repeat("x", 43))
	r.AddCookie(&http.Cookie{Name: hostPrefix + sessionCookie, Value: "x"}) //nolint:gosec // a request cookie
	if got := requestAuthKind(r); got != authBoth {
		t.Errorf("Bearer with __Host- session: %v, want %v", got, authBoth)
	}
	e := httpsEnv(t)
	httpsSetup(t, e)
	host := sessionCookieOf(t, e.login("admin", adminPassword, false, httpsOrigin))
	rec := e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(host), withHeader("Authorization", "Bearer orrby_"+strings.Repeat("y", 43)))
	wantStatus(t, rec, http.StatusBadRequest)
}

// #329, security review (mutation M7): X-Forwarded-Proto counts from a
// trusted proxy (the cookies are __Host-, Secure), never from another
// peer (old name, not Secure).
func TestHostCookieForwardedProto(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")} })
	e.setupAdmin()
	proto := withHeader("X-Forwarded-Proto", "https")
	for _, c := range []struct {
		peer   string
		name   string
		secure bool
	}{{"10.1.2.3:4000", hostPrefix + sessionCookie, true}, {"192.0.2.7:4000", sessionCookie, false}} {
		rec := e.login("admin", adminPassword, false, proto, withRemote(c.peer))
		wantStatus(t, rec, http.StatusOK)
		got := sessionCookieOf(t, rec)
		if got.Name != c.name || got.Secure != c.secure {
			t.Errorf("peer %s: %s secure=%v, want %s secure=%v", c.peer, got.Name, got.Secure, c.name, c.secure)
		}
	}
}

// #329, security review (finding 4): an addon's JSON answer is no-store
// when the addon sets no policy (the Notes write theirs this way), through
// WriteHeader or a first Write; its own policy stays, and its files keep
// theirs (none here: the browser's default).
func TestAddonJSONNoStore(t *testing.T) {
	jsonLikeNotes := func(cacheControl string, writeHeader bool) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			if cacheControl != "" {
				w.Header().Set("Cache-Control", cacheControl)
			}
			if writeHeader {
				w.WriteHeader(http.StatusOK)
			}
			_, _ = w.Write([]byte(`{"body":"secret"}`))
		})
	}
	file := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG"))
	})
	reg := fakeAddons{
		states: map[string]AddonState{"notes": AddonRunning, "plain": AddonRunning, "own": AddonRunning, "files": AddonRunning},
		handlers: map[string]http.Handler{
			"notes": jsonLikeNotes("", true), "plain": jsonLikeNotes("", false),
			"own": jsonLikeNotes("private, max-age=60", true), "files": file,
		},
	}
	e := newEnv(t, func(o *Options) { o.Addons = reg })
	admin := e.setupAdmin()
	for id, want := range map[string]string{"notes": "no-store", "plain": "no-store", "own": "private, max-age=60", "files": ""} {
		rec := e.do(http.MethodGet, "/api/v1/addons/"+id+"/x", nil, withCookie(admin))
		wantStatus(t, rec, http.StatusOK)
		if got := rec.Header().Get("Cache-Control"); got != want {
			t.Errorf("addon %s: Cache-Control %q, want %q", id, got, want)
		}
	}
}

func TestAddonNoStorePure(t *testing.T) {
	for ct, want := range map[string]string{
		"application/json": "no-store", "application/problem+json; charset=utf-8": "no-store",
		"text/plain": "", "image/jpeg": "", "": "", "application/octet-stream": "",
	} {
		h := http.Header{"Content-Type": {ct}}
		addonNoStore(h)
		if got := h.Get("Cache-Control"); got != want {
			t.Errorf("%q: %q, want %q", ct, got, want)
		}
	}
}
