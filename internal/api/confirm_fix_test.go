package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/directory"
	"github.com/quelquun667/orrby/internal/secrets"
)

// The fixes of the confirmed mode after its reviews (#329).

var tokenBody = map[string]any{"name": "x", "scope": "read"}

// ssoSignInAs makes the provider of f vouch for subject (signed in at
// authTime, zero: no auth_time) and runs an SSO sign-in; it returns the
// callback's answer.
func (e *testEnv) ssoSignInAs(f *fakeDirectory, subject, username string, authTime time.Time) *httptest.ResponseRecorder {
	e.t.Helper()
	f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
		return addon.Identity{Issuer: linkIssuer, Subject: subject, Nonce: l.Nonce, Allowed: true, Username: username,
			AuthTime: authTime}, nil
	}
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return=/", nil)
	return e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {"c"}, "state": {f.started.State}}.Encode(),
		nil, withCookie(rec.Result().Cookies()[0]))
}

func TestSSOSignInConfirmedAt(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	cases := []struct {
		name string
		at   time.Time
		want int64
	}{
		{"no auth_time", time.Time{}, 0},
		{"an hour ago", now.Add(-time.Hour), 0},
		{"10 min 01 s ago", now.Add(-10*time.Minute - time.Second), 0},
		{"10 min ago", now.Add(-10 * time.Minute), now.Add(-10 * time.Minute).Unix()},
		{"9 min ago", now.Add(-9 * time.Minute), now.Add(-9 * time.Minute).Unix()},
		{"30 s ahead", now.Add(30 * time.Second), now.Unix()},
		{"2 min ahead", now.Add(2 * time.Minute), 0},
	}
	for _, c := range cases {
		if got := ssoSignInConfirmedAt(c.at, now); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// Point 1 (review secu 1): an SSO sign-in where nothing was typed confirms
// the session only when the provider says it signed the person in within
// confirmWindow. The reviewer's probe TestProbeSilentSSOSignInConfirms
// (auth_time an hour old, then a token: 201) is the first case.
func TestSilentSSOSignInDoesNotConfirm(t *testing.T) {
	e, f, _ := newLinkEnv(t)
	signIn := func(at time.Time) *http.Cookie {
		t.Helper()
		rec := e.ssoSignInAs(f, "sub-nina", "nina", at)
		wantStatus(t, rec, http.StatusFound)
		return sessionCookieOf(t, rec)
	}
	nina := signIn(e.clock.Add(-time.Hour))
	if n := e.unconfirmedSessions(); n != 1 {
		t.Errorf("%d unconfirmed sessions, want 1", n)
	}
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/account/tokens", tokenBody, withCookie(nina)), confirmBySSO, false)
	me := decodeJSONBody[meJSON](t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(nina)))
	if me.Confirm.Until != nil {
		t.Errorf("a silent sign-in holds until %s", *me.Confirm.Until)
	}
	// No auth_time at all: the same.
	nina = signIn(time.Time{})
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/account/tokens", tokenBody, withCookie(nina)), confirmBySSO, false)
	// A sign-in the provider made 9 minutes ago: confirmed from then on.
	at := e.clock.Add(-9 * time.Minute)
	nina = signIn(at)
	me = decodeJSONBody[meJSON](t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(nina)))
	if want := isoTime(at.Add(confirmWindow).Unix()); me.Confirm.Until == nil || *me.Confirm.Until != want {
		t.Errorf("until = %v, want %s (the provider's sign-in, not the callback)", me.Confirm.Until, want)
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/tokens", tokenBody, withCookie(nina)), http.StatusCreated)
}

// turnOnTwoFactorOf turns two-step sign-in on for the account id, as the
// setup would, and returns its secret.
func (e *testEnv) turnOnTwoFactorOf(id int64) string {
	e.t.Helper()
	_, secret, err := auth.NewTOTPSecret()
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.srv.secrets.Put(e.t.Context(), totpSecretName(id), secrets.NewValue(secret)); err != nil {
		e.t.Fatal(err)
	}
	if err := e.srv.q.CreateUserTOTP(e.t.Context(), store.CreateUserTOTPParams{UserID: id}); err != nil {
		e.t.Fatal(err)
	}
	return secret
}

// Point 2 (review secu 2, integ 1): an SSO-only account with two-step
// sign-in confirms with its code, asked before the provider, and the
// session closes once its tries are used. Also point 1: the SSO sign-in
// whose code Orrby asked after the provider confirms the session.
func TestConfirmThroughSSOAsksTheCode(t *testing.T) {
	e, f := newPasswordOffVaultEnv(t) // a vault, which two-step sign-in needs
	wantStatus(t, e.ssoSignInAs(f, "sub-nina", "nina", time.Time{}), http.StatusFound)
	secret := e.turnOnTwoFactorOf(int64(e.count(`SELECT id FROM users WHERE username = 'nina'`)))
	rec := e.ssoSignInAs(f, "sub-nina", "nina", time.Time{})
	token, ok := strings.CutPrefix(rec.Header().Get("Location"), "/login#sso2fa=")
	if !ok {
		t.Fatalf("no code step after the provider: %q", rec.Header().Get("Location"))
	}
	rec = e.code(token, codeAt(t, secret, e.clock))
	wantStatus(t, rec, http.StatusOK)
	nina := sessionCookieOf(t, rec)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/tokens", tokenBody, withCookie(nina)), http.StatusCreated)

	e.staleBy()
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/account/tokens", tokenBody, withCookie(nina)), confirmBySSO, true)
	start := func(code string) *httptest.ResponseRecorder {
		return e.do(http.MethodPost, "/api/v1/auth/confirm/sso", map[string]any{"return": "/account", "code": code}, withCookie(nina))
	}
	before := f.started.State
	for _, code := range []string{"", "000000"} {
		rec := start(code)
		wantError(t, rec, http.StatusForbidden, "invalid_code")
		if strings.Contains(rec.Body.String(), "url") || f.started.State != before {
			t.Errorf("code %q: the provider was asked: %s", code, rec.Body)
		}
		for _, ck := range rec.Result().Cookies() {
			if isCookie(ck, ssoCookie) && ck.Value != "" {
				t.Errorf("code %q: a confirmation is in flight", code)
			}
		}
	}
	rec = start(codeAt(t, secret, e.clock))
	wantStatus(t, rec, http.StatusOK)
	if !strings.HasPrefix(decodeJSONBody[map[string]string](t, rec)["url"], linkIssuer+"/authorize?") {
		t.Fatalf("no address of the provider: %s", rec.Body)
	}
	var sso *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		if isCookie(ck, ssoCookie) && ck.Value != "" {
			sso = ck
		}
	}
	if loc := e.linkBack(f, sso, withCookie(nina)); loc != "/account?confirm=ok" {
		t.Fatalf("the confirmation came back to %q", loc)
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/tokens", tokenBody, withCookie(nina)), http.StatusCreated)

	// Wrong codes use the session's tries; then it is closed.
	e.staleBy()
	for i := 0; ; i++ {
		rec = start("000000")
		if rec.Code != http.StatusForbidden || i > reauthMaxPerSession {
			break
		}
		wantError(t, rec, http.StatusForbidden, "invalid_code")
	}
	wantError(t, rec, http.StatusUnauthorized, "unauthenticated")
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(nina)), http.StatusUnauthorized)
}

// The password's way: wrong codes close the session too.
func TestConfirmWrongCodesCloseTheSession(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	e.enable(alex)
	e.staleBy()
	var rec *httptest.ResponseRecorder
	for i := 0; ; i++ {
		rec = e.do(http.MethodPost, "/api/v1/auth/confirm", map[string]any{"password": userPassword, "code": "000000"},
			withCookie(alex))
		if rec.Code != http.StatusForbidden || i > reauthMaxPerSession {
			break
		}
		wantError(t, rec, http.StatusForbidden, "invalid_code")
	}
	wantError(t, rec, http.StatusUnauthorized, "unauthenticated")
}

func TestSetupConfirmedAt(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	mine, other := []byte("session-a"), []byte("session-b")
	at := now.Add(-9 * time.Minute)
	cases := []struct {
		name  string
		stamp string
		want  int64
	}{
		{"this session, 9 min ago", setupStamp(at, mine), at.Unix()},
		{"this session, 10 min 01 s ago", setupStamp(now.Add(-10*time.Minute-time.Second), mine), 0},
		{"another session", setupStamp(at, other), 0},
		{"none kept", "", 0},
		{"no session", setupStamp(at, nil), 0},
		{"garbled", "x " + directory.SessionPrint(mine), 0},
	}
	for _, c := range cases {
		if got := setupConfirmedAt(c.stamp, mine, now); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// Point 3 (review secu 3): turning two-step sign-in on confirms the
// renewed session only when the setup's password was typed in it within
// confirmWindow; otherwise it keeps its own confirmation. The reviewer's
// probe TestProbeLateEnableConfirms (setup, 20 min, enable, then a token:
// 201) is the first case.
func TestLateEnableDoesNotConfirm(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	setup := func(c *http.Cookie) string {
		t.Helper()
		rec := e.do(http.MethodPost, "/api/v1/auth/2fa/setup", map[string]any{"password": userPassword}, withCookie(c))
		wantStatus(t, rec, http.StatusOK)
		return decodeJSONBody[setupJSON](t, rec).Secret
	}
	enable := func(c *http.Cookie, secret string) {
		t.Helper()
		rec := e.do(http.MethodPost, "/api/v1/auth/2fa/enable", map[string]any{"code": codeAt(t, secret, e.clock)}, withCookie(c))
		wantStatus(t, rec, http.StatusOK)
		keepRenewed(t, c, rec)
	}
	secret := setup(alex)
	e.clock = e.clock.Add(20 * time.Minute)
	enable(alex, secret)
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/account/tokens", tokenBody, withCookie(alex)), confirmByPassword, true)

	// Within the window, but the setup ran in another session.
	e.exec(`DELETE FROM user_totp`)
	other := e.signIn("alex", userPassword)
	e.staleBy()
	secret = setup(other)
	e.clock = e.clock.Add(time.Minute)
	enable(alex, secret)
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/account/tokens", tokenBody, withCookie(alex)), confirmByPassword, true)

	// Setup and activation in this session, 9 minutes apart: confirmed at
	// the setup's password.
	e.exec(`DELETE FROM user_totp`)
	e.staleBy()
	typed := e.clock
	secret = setup(alex)
	e.clock = e.clock.Add(9 * time.Minute)
	enable(alex, secret)
	me := decodeJSONBody[meJSON](t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex)))
	if want := isoTime(typed.Add(confirmWindow).Unix()); me.Confirm.Until == nil || *me.Confirm.Until != want {
		t.Errorf("until = %v, want %s", me.Confirm.Until, want)
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/tokens", tokenBody, withCookie(alex)), http.StatusCreated)
}

func TestConfirmMethodOfASSOAccountWithAPassword(t *testing.T) {
	sso := directory.Account{Source: directory.SourceOIDC, HasPassword: true}
	if got := confirmMethodOf(sso, false); got != confirmByPassword {
		t.Errorf("the SSO's, with a password it signs in with: %q", got)
	}
	if got := confirmMethodOf(sso, true); got != confirmBySSO {
		t.Errorf("the SSO's, its password kept off: %q", got)
	}
}

// Point 4 (review secu 5b, integ 4): who can sign in with a password
// confirms with it, even an account the SSO created; who cannot (the SSO
// option keeps a local account's password off) confirms at the provider.
func TestConfirmMethodFollowsTheSignIn(t *testing.T) {
	// An account the SSO created never has a password: the schema refuses
	// one to any account but a local one (users' CHECK constraint, seen
	// when this test tried to give nina one), so that case is the pure
	// test's (TestConfirmMethodOfASSOAccountWithAPassword) only.
	//
	// A local account with a password, which the SSO option keeps off.
	e, f, _ := newPasswordOffEnv(t)
	rec := e.ssoSignInAs(f, "sub-alex", "alex", e.clock)
	wantStatus(t, rec, http.StatusFound)
	alex := sessionCookieOf(t, rec)
	e.staleBy()
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/account/tokens", tokenBody, withCookie(alex)), confirmBySSO, false)
	wantError(t, e.do(http.MethodPost, "/api/v1/auth/confirm", map[string]any{"password": userPassword}, withCookie(alex)),
		http.StatusForbidden, "confirm_by_sso")
	wantConfirmRequired(t, e.do(http.MethodPost, "/api/v1/account/tokens", tokenBody, withCookie(alex)), confirmBySSO, false)
}

// Point 5 (review secu 4, integ 2): a session that ends during its
// confirmation, without the gate (the expiry, a row gone), is not
// confirmed: the password's way answers 401.
func TestConfirmSessionEndedMeanwhile(t *testing.T) {
	e, _, alex, _ := alexEnv(t)
	send := holdRequest(t, e, http.MethodPost, "/api/v1/auth/confirm", map[string]any{"password": userPassword}, alex)
	e.exec(`DELETE FROM sessions`)
	wantError(t, send(), http.StatusUnauthorized, "unauthenticated")
}

// The provider's way: the session ends while the person is at the
// provider; the return writes nothing and says so.
func TestConfirmThroughSSOSessionEndedMeanwhile(t *testing.T) {
	e, f, _ := newLinkEnv(t)
	rec := e.ssoSignInAs(f, "sub-nina", "nina", e.clock)
	nina := sessionCookieOf(t, rec)
	e.staleBy()
	rec = e.do(http.MethodPost, "/api/v1/auth/confirm/sso", map[string]any{"return": "/account"}, withCookie(nina))
	wantStatus(t, rec, http.StatusOK)
	var sso *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		if isCookie(ck, ssoCookie) && ck.Value != "" {
			sso = ck
		}
	}
	f.identity = func(l addon.LoginFinish) (addon.Identity, error) {
		e.exec(`DELETE FROM sessions`)
		return addon.Identity{Issuer: linkIssuer, Subject: "sub-nina", Nonce: l.Nonce, Allowed: true, Username: "nina",
			AuthTime: e.clock}, nil
	}
	if loc := e.linkBack(f, sso, withCookie(nina)); loc != "/account?confirm=session" {
		t.Errorf("came back to %q", loc)
	}
	if n := e.count(`SELECT count(*) FROM sessions WHERE confirmed_at IS NOT NULL`); n != 0 {
		t.Errorf("%d sessions confirmed", n)
	}
}

// unconfirmedAddonWrites are the writes of the addons' own APIs that ask
// no confirmation, with their reason (the table of the PR); the confirmed
// ones are confirmedAddonWrites.
var unconfirmedAddonWrites = map[string]string{
	"DELETE ldap /password":    "only stops the directory's sign-ins, as removing the addon does (addons/apply)",
	"POST ldap /test":          "a check with the saved settings, changes nothing",
	"POST ldap /sync":          "applies settings already confirmed; a held sync waits for /admin/directory, which is confirmed",
	"DELETE sso /secret":       "only stops the SSO sign-ins, as removing the addon does (addons/apply)",
	"POST sso /test":           "a check of the provider, changes nothing",
	"POST ntfsimport /preview": "reads a listing, writes nothing",
	"POST ntfsimport /apply":   "folder rights, as the groups give: no account, role or sign-in",
}

// Point 6 (review integ 3): chi does not see the addons' own routes (one
// pattern, serveAddon answers): they are classed here, and checked through
// the guard.
func TestConfirmAddonWrites(t *testing.T) {
	for key := range confirmedAddonWrites {
		if _, both := unconfirmedAddonWrites[key]; both {
			t.Errorf("%s is both confirmed and listed as not", key)
		}
	}
	for key := range unconfirmedAddonWrites {
		f := strings.SplitN(key, " ", 3)
		if addonNeedsConfirm(f[0], f[1], f[2]) {
			t.Errorf("%s asks a confirmation and is listed as not", key)
		}
	}
	cases := []struct {
		method, id, path string
		want             bool
	}{
		{"PUT", "sso", "/secret", true},
		{"PUT", "ldap", "/password", true},
		{"GET", "sso", "/status", false},
		{"PUT", "sso", "/secret/", false},
		{"PUT", "notes", "/secret", false},
		{"PUT", "SSO", "/secret", false},
	}
	for _, c := range cases {
		if got := addonNeedsConfirm(c.method, c.id, c.path); got != c.want {
			t.Errorf("addonNeedsConfirm(%s %s %s) = %v, want %v", c.method, c.id, c.path, got, c.want)
		}
	}

	e := newEnv(t)
	routes, ok := e.h.(chi.Routes)
	if !ok {
		t.Fatalf("the handler is a %T", e.h)
	}
	seen := false
	if err := chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		r, _ := strings.CutPrefix(route, "/api/v1")
		switch {
		case r == addonRoute:
			seen = true
		case strings.HasPrefix(r, "/addons/") && method != http.MethodGet && method != http.MethodHead &&
			!needsConfirm(method, r, "") && unconfirmedWrites[method+" "+r] == "":
			t.Errorf("%s %s writes under /addons without a confirmation nor a reason", method, r)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !seen {
		t.Fatalf("the router has no %s: addonNeedsConfirm is never asked", addonRoute)
	}

	// Through the guard: an administrator's stale session is refused before
	// the addon (none runs here), whatever the escapes; a non-administrator
	// goes on to the addon, which refuses them.
	admin := e.setupAdmin()
	e.createUser(admin, "sam", false)
	sam := e.signIn("sam", userPassword)
	e.staleBy()
	for _, p := range []string{"/api/v1/addons/sso/secret", "/api/v1/addons/sso/%73ecret", "/api/v1/addons/ldap/password"} {
		wantConfirmRequired(t, e.do(http.MethodPut, p, map[string]any{"secret": "x"}, withCookie(admin)), confirmByPassword, false)
	}
	for _, m := range []string{http.MethodDelete, http.MethodGet} {
		if rec := e.do(m, "/api/v1/addons/sso/secret", nil, withCookie(admin)); strings.Contains(rec.Body.String(), "confirm_required") {
			t.Errorf("%s /addons/sso/secret asks a confirmation", m)
		}
	}
	if rec := e.do(http.MethodPut, "/api/v1/addons/sso/secret", map[string]any{}, withCookie(sam)); strings.Contains(rec.Body.String(), "confirm_required") {
		t.Error("a person who is not an administrator is asked to confirm an addon's administration")
	}
}

// The renewal never lowers a confirmation (cross-check of the review fixes
// of #329): an activation that confirms nothing by itself (the setup ran in
// another session) leaves the session as confirmed as it was.
func TestRenewalKeepsTheLaterConfirmation(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	signedIn := e.clock
	other := e.signIn("alex", userPassword)
	rec := e.do(http.MethodPost, "/api/v1/auth/2fa/setup", map[string]any{"password": userPassword}, withCookie(other))
	wantStatus(t, rec, http.StatusOK)
	secret := decodeJSONBody[setupJSON](t, rec).Secret
	e.clock = e.clock.Add(time.Minute)
	rec = e.do(http.MethodPost, "/api/v1/auth/2fa/enable", map[string]any{"code": codeAt(t, secret, e.clock)}, withCookie(alex))
	wantStatus(t, rec, http.StatusOK)
	keepRenewed(t, alex, rec)
	me := decodeJSONBody[meJSON](t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex)))
	if want := isoTime(signedIn.Add(confirmWindow).Unix()); me.Confirm.Until == nil || *me.Confirm.Until != want {
		t.Errorf("until = %v, want %s (the sign-in's confirmation, kept by the renewal)", me.Confirm.Until, want)
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/tokens", tokenBody, withCookie(alex)), http.StatusCreated)
}
