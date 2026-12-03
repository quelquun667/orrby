package api

import (
	"strings"
	"testing"
)

// The code step of a sign-in by single sign-on is never refused by the
// option "linked accounts no longer sign in with a password" (#325): the
// SSO callback marks its token, and the code step skips the option for it.
// Found by the counter-check of #334: the guard added to the code step
// refused the SSO sign-in of a linked account with two-step sign-in.

// The callback marks the token of its code step.
func TestSSOCallbackMarksItsCodeStep(t *testing.T) {
	e, p := ssoFixEnv(t, nil)
	if _, s := ssoRoundTrip(t, e, p, "/"); s == nil {
		t.Fatal("first sign-in")
	}
	e.exec(`INSERT INTO user_totp (user_id) SELECT id FROM users WHERE username = 'alex'`)
	loc, s := ssoRoundTrip(t, e, p, "/")
	token, ok := strings.CutPrefix(loc, "/login#sso2fa=")
	if s != nil || !ok || token == "" {
		t.Fatalf("two-step sign-in: %q, session %v", loc, s)
	}
	ch, ok := e.srv.challenges.get(e.srv.now(), token)
	if !ok || !ch.viaSSO {
		t.Fatalf("the code step of the SSO callback is not marked: %+v, %v", ch, ok)
	}
}

// A marked token gets its session with the option on; the same account's
// code step after a password is refused (TestPasswordOffRefusesTheCodeStepBegunBefore).
func TestPasswordOffLetsTheSSOCodeStepThrough(t *testing.T) {
	e, f := newPasswordOffVaultEnv(t)
	_, recovery := e.codeStep("alex", userPassword) // turns two-step sign-in on
	f.passwordOff = true
	u, err := e.srv.q.GetUserByUsername(t.Context(), "alex")
	if err != nil {
		t.Fatal(err)
	}
	// A token of the SSO callback carries the identity it signed in with,
	// still linked when the code is given (#329).
	e.exec(`INSERT INTO user_identities (user_id, issuer, subject, created_at, name) VALUES (?, 'https://idp.test', 'sub-alex', 0, 'alex')`, u.ID)
	token, err := e.srv.challenges.add(e.srv.now(), &challenge{userID: u.ID, codeKey: codeLimitKey(u.ID, ""), viaSSO: true,
		ssoIssuer: "https://idp.test", ssoSubject: "sub-alex"})
	if err != nil {
		t.Fatal(err)
	}
	rec := e.code(token, recovery)
	if rec.Code != 200 || !hasSession(rec) {
		t.Fatalf("the SSO sign-in with two-step sign-in was refused: %d %s", rec.Code, rec.Body)
	}
}
