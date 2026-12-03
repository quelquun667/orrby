package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The SSO addon's option "the accounts linked to single sign-on no longer
// sign in with a password" (#325; owner's decision, 2026-11-27): the
// sign-in, the unlink and the account page.

// newPasswordOffEnv is newLinkEnv with the option on, alex (local) and lou
// (directory) linked to the provider, and sam (local) not linked.
func newPasswordOffEnv(t *testing.T) (*testEnv, *fakeDirectory, *http.Cookie) {
	t.Helper()
	e, f, admin := newLinkEnv(t)
	e.createUser(admin, "sam", false)
	e.linkIdentity("alex", "sub-alex")
	e.linkIdentity("lou", "sub-lou")
	f.passwordOff = true
	return e, f, admin
}

// linkIdentity links name to the provider's subject.
func (e *testEnv) linkIdentity(name, subject string) {
	e.t.Helper()
	e.exec(`INSERT INTO user_identities (user_id, issuer, subject, created_at)
		VALUES ((SELECT id FROM users WHERE username = ?), ?, ?, 1)`, name, linkIssuer, subject)
}

// wantSSORequired checks the refusal of a right password: 403 sso_required,
// no session, no code step.
func wantSSORequired(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	body := rec.Body.String()
	if rec.Code != http.StatusForbidden || !strings.Contains(body, `"code":"sso_required"`) {
		t.Fatalf("want 403 sso_required, got %d %s", rec.Code, body)
	}
	if hasSession(rec) {
		t.Error("a refused password opened a session")
	}
	if strings.Contains(body, "twoFactor") || strings.Contains(body, "token") {
		t.Errorf("a refused password asked the code: %s", body)
	}
}

func TestPasswordOffWrongPasswordTellsNothing(t *testing.T) {
	e, _, _ := newPasswordOffEnv(t)
	linked := e.login("alex", "wrong-password-1", false)
	unlinked := e.login("sam", "wrong-password-1", false)
	unknown := e.login("nobody", "wrong-password-1", false)
	for _, rec := range []*httptest.ResponseRecorder{linked, unlinked, unknown} {
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("status %d, want 401", rec.Code)
		}
	}
	if linked.Body.String() != unlinked.Body.String() || linked.Body.String() != unknown.Body.String() {
		t.Errorf("a wrong password tells the account apart:\n%s\n%s\n%s", linked.Body, unlinked.Body, unknown.Body)
	}
	if strings.Contains(linked.Body.String(), "sso") || strings.Contains(linked.Body.String(), "single sign-on") {
		t.Errorf("a wrong password speaks of the SSO: %s", linked.Body)
	}
}

func TestPasswordOffRefusesTheRightPassword(t *testing.T) {
	e, f, _ := newPasswordOffEnv(t)
	sessions := e.count(`SELECT count(*) FROM sessions`)
	rec := e.login("alex", userPassword, false)
	wantSSORequired(t, rec)
	// Two-step sign-in on: still no code step.
	e.exec(`INSERT INTO user_totp (user_id) SELECT id FROM users WHERE username = 'alex'`)
	rec = e.login("alex", userPassword, false)
	wantSSORequired(t, rec)
	// A directory account: the directory's password is refused the same way.
	rec = e.login("lou", "Directory-pass1", false)
	wantSSORequired(t, rec)
	if e.count(`SELECT count(*) FROM sessions`) != sessions {
		t.Error("a refused password left a session")
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'auth.login_failed'
		AND json_extract(details, '$.reason') = 'sso_required'`); n != 3 {
		t.Errorf("%d refusals journaled with sso_required, want 3", n)
	}
	// Not a wrong password: refused many times, the right password of an
	// unlinked account from the same address still gets in, and alex's
	// failures are not counted (no 429).
	for range loginMaxPerUser + 2 {
		rec = e.login("alex", userPassword, false)
		wantSSORequired(t, rec)
	}
	wantStatus(t, e.login("sam", userPassword, false), http.StatusOK)
	// An unlinked account and an SSO account: unchanged.
	n := f.calls.Load()
	wantStatus(t, e.login("kim", "Directory-pass1", false), http.StatusUnauthorized)
	if f.calls.Load() != n {
		t.Error("the directory was asked for an SSO account")
	}
}

func TestPasswordOffKeepsTheRescueAdmin(t *testing.T) {
	e, _, _ := newPasswordOffEnv(t)
	e.linkIdentity("admin", "sub-admin")
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
}

func TestPasswordOffHoldsOnlyWhileTheAddonSignsIn(t *testing.T) {
	cases := []struct {
		name string
		set  func(f *fakeDirectory)
	}{
		{"option off", func(f *fakeDirectory) { f.passwordOff = false }},
		{"addon in error", func(f *fakeDirectory) { f.inError = true }},
		{"addon removed", func(f *fakeDirectory) { f.noLogin = true }},
		{"sign-in closed", func(f *fakeDirectory) { f.open = false }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, f, _ := newPasswordOffEnv(t)
			c.set(f)
			wantStatus(t, e.login("alex", userPassword, false), http.StatusOK)
		})
	}
}

func TestPasswordOffRefusesTheUnlink(t *testing.T) {
	e, f, _ := newPasswordOffEnv(t)
	// A session opened before the option was on stays valid.
	f.passwordOff = false
	c := e.signIn("alex", userPassword)
	f.passwordOff = true
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(c)), http.StatusOK)

	rec := e.do(http.MethodGet, "/api/v1/account/sso", nil, withCookie(c))
	if got := decodeJSONBody[accountSSOJSON](t, rec); !got.Linked || !got.PasswordOff || got.CanUnlink {
		t.Errorf("account page: %+v", got)
	}
	rec = e.do(http.MethodPost, "/api/v1/account/sso/unlink", map[string]any{"password": userPassword}, withCookie(c))
	wantCode(t, rec, http.StatusForbidden, "sso_required")
	if e.identities("alex") != 1 {
		t.Error("the unlink went through")
	}

	// Not linked yet: the page says the option will hold once linked.
	cs := e.signIn("sam", userPassword)
	rec = e.do(http.MethodGet, "/api/v1/account/sso", nil, withCookie(cs))
	if got := decodeJSONBody[accountSSOJSON](t, rec); got.Linked || !got.PasswordOff || !got.CanLink {
		t.Errorf("unlinked account page: %+v", got)
	}

	// The rescue administrator unlinks.
	e.linkIdentity("admin", "sub-admin")
	ca := e.signIn("admin", adminPassword)
	rec = e.do(http.MethodGet, "/api/v1/account/sso", nil, withCookie(ca))
	if got := decodeJSONBody[accountSSOJSON](t, rec); got.PasswordOff || !got.CanUnlink {
		t.Errorf("rescue admin's page: %+v", got)
	}
	rec = e.do(http.MethodPost, "/api/v1/account/sso/unlink", map[string]any{"password": adminPassword}, withCookie(ca))
	wantStatus(t, rec, http.StatusNoContent)

	// The option off again: alex unlinks.
	f.passwordOff = false
	rec = e.do(http.MethodPost, "/api/v1/account/sso/unlink", map[string]any{"password": userPassword}, withCookie(c))
	wantStatus(t, rec, http.StatusNoContent)
}

// The settings journal names the option only when it changes (#277's rule).
func TestPasswordOffSettingJournaledWhenItChanges(t *testing.T) {
	off := json.RawMessage(`{"issuer":"https://idp.example","clientId":"c","linkedNoPassword":false}`)
	on := json.RawMessage(`{"issuer":"https://idp.example","clientId":"c","linkedNoPassword":true}`)
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(on, &obj); err != nil {
		t.Fatal(err)
	}
	if evs := addonSettingsEvents("sso", obj, on, on); len(evs) != 0 {
		t.Errorf("the same settings again: %d lines", len(evs))
	}
	evs := addonSettingsEvents("sso", obj, off, on)
	if len(evs) != 1 || evs[0].Details["setting"] != "linkedNoPassword" {
		t.Errorf("the option turned on: %+v", evs)
	}
}
