package api

import (
	"net/http"
	"testing"
)

// The SSO addon's option (#325) asked again when a session opens: the code
// step begun before the option was on, and the option turned on between
// the check of the password and the session.

// newPasswordOffVaultEnv is newPasswordOffEnv with a secret store, which
// two-step sign-in needs, and the option off (the tests turn it on).
func newPasswordOffVaultEnv(t *testing.T) (*testEnv, *fakeDirectory) {
	t.Helper()
	f := &fakeDirectory{verify: dirOK("g-lou", "lou", true), open: true, label: "Dex"}
	e := newEnv(t, withVault(t))
	admin := e.setupAdmin()
	e.srv.dirAddons = f
	e.srv.envBaseURL = "https://orrby.example"
	// Over https the session cookie is __Host- (#329).
	admin = &http.Cookie{Name: hostPrefix + admin.Name, Value: admin.Value} //nolint:gosec // a request cookie
	e.createUser(admin, "alex", false)
	e.linkIdentity("alex", "sub-alex")
	return e, f
}

// codeStep turns on two-step sign-in for name, signs in again with the
// password and returns the token of the code step and a recovery code.
func (e *testEnv) codeStep(name, password string) (token, recovery string) {
	e.t.Helper()
	c := e.signIn(name, password)
	rec := e.do(http.MethodPost, "/api/v1/auth/2fa/setup", map[string]any{"password": password}, withCookie(c))
	wantStatus(e.t, rec, http.StatusOK)
	setup := decodeJSONBody[setupJSON](e.t, rec)
	rec = e.do(http.MethodPost, "/api/v1/auth/2fa/enable", map[string]any{"code": codeAt(e.t, setup.Secret, e.clock)}, withCookie(c))
	wantStatus(e.t, rec, http.StatusOK)
	codes := decodeJSONBody[struct {
		RecoveryCodes []string `json:"recoveryCodes"`
	}](e.t, rec).RecoveryCodes
	rec = e.login(name, password, false)
	wantStatus(e.t, rec, http.StatusOK)
	body := decodeJSONBody[struct {
		TwoFactor struct {
			Token string `json:"token"`
		} `json:"twoFactor"`
	}](e.t, rec)
	if body.TwoFactor.Token == "" {
		e.t.Fatalf("no code step: %s", rec.Body)
	}
	return body.TwoFactor.Token, codes[0]
}

// A code step begun before the option was turned on does not open a
// session once it holds: the right code gets 403 sso_required, the token is
// gone, and the refusal is journaled.
func TestPasswordOffRefusesTheCodeStepBegunBefore(t *testing.T) {
	e, f := newPasswordOffVaultEnv(t)
	token, recovery := e.codeStep("alex", userPassword)
	f.passwordOff = true // the administrator turns the option on
	sessions := e.count(`SELECT count(*) FROM sessions`)
	rec := e.code(token, recovery)
	wantSSORequired(t, rec)
	if e.count(`SELECT count(*) FROM sessions`) != sessions {
		t.Error("the code step left a session")
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'auth.login_failed'
		AND json_extract(details, '$.reason') = 'sso_required'`); n != 1 {
		t.Errorf("%d refusals journaled with sso_required, want 1", n)
	}
	// The token was traded: a second try does not find it.
	wantStatus(t, e.code(token, recovery), http.StatusUnauthorized)
}

// The same code step of a rescue administrator opens the session.
func TestPasswordOffKeepsTheRescueAdminsCodeStep(t *testing.T) {
	e, f := newPasswordOffVaultEnv(t)
	e.linkIdentity("admin", "sub-admin")
	token, recovery := e.codeStep("admin", adminPassword)
	f.passwordOff = true
	rec := e.code(token, recovery)
	wantStatus(t, rec, http.StatusOK)
	if !hasSession(rec) {
		t.Error("the rescue administrator's code step opened no session")
	}
}

// The option turned on between the check of the password and the opening
// of the session: login asks again in the transaction that opens it.
func TestPasswordOffAskedAgainWhenTheSessionOpens(t *testing.T) {
	e, f, _ := newPasswordOffEnv(t)
	f.passwordOff = false
	f.offFromCall = f.policyCalls.Load() + 2 // the first check says no, the opening says yes
	sessions := e.count(`SELECT count(*) FROM sessions`)
	rec := e.login("alex", userPassword, false)
	wantSSORequired(t, rec)
	if e.count(`SELECT count(*) FROM sessions`) != sessions {
		t.Error("the sign-in left a session")
	}
}
