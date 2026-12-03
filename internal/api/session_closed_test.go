package api

// #329: a session, or a sign-in waiting for its code, dies with what let it
// in. Each test holds a request at the moment the security review found
// (its body not sent yet, or its password check running), changes the
// account, then lets the request go on: it must be refused, with nothing
// written.

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// heldBody is a request body that blocks its first read until release is
// closed; started is closed when the handler begins reading it (the session
// middleware has run).
type heldBody struct {
	started, release chan struct{}
	data             *bytes.Reader
	once             bool
}

func (g *heldBody) Read(p []byte) (int, error) {
	if !g.once {
		g.once = true
		close(g.started)
		<-g.release
	}
	return g.data.Read(p)
}

// holdRequest sends method path with cookie and body, and returns once the
// handler waits for the body; send lets the body go and returns the answer.
func holdRequest(t *testing.T, e *testEnv, method, path string, body any, cookie *http.Cookie) (send func() *httptest.ResponseRecorder) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	g := &heldBody{started: make(chan struct{}), release: make(chan struct{}), data: bytes.NewReader(raw)}
	r := httptest.NewRequestWithContext(t.Context(), method, path, g)
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(cookie)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); e.h.ServeHTTP(rec, r) }()
	select {
	case <-g.started:
	case <-done:
		t.Fatalf("%s %s answered %d before reading its body: %s", method, path, rec.Code, rec.Body.String())
	}
	return func() *httptest.ResponseRecorder {
		close(g.release)
		<-done
		return rec
	}
}

// The coffre-installation finding: a token asked for by a session that an
// admin's password reset ended while its body was held is not created.
func TestSessionClosedTokenCreationAcrossPasswordReset(t *testing.T) {
	e, admin, alex, alexID := alexEnv(t)
	send := holdRequest(t, e, http.MethodPost, "/api/v1/account/tokens", map[string]any{"name": "late", "scope": "read_write"}, alex)
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"password": "another-password-2"}, withCookie(admin)), http.StatusOK)
	rec := send()
	wantError(t, rec, http.StatusUnauthorized, "unauthenticated")
	if n := e.count(`SELECT count(*) FROM api_tokens WHERE name = 'late'`); n != 0 {
		t.Errorf("%d token(s) created by the ended session", n)
	}
}

// coffre-2, finding 1: a stolen admin session, ended by the admin's own
// password change while its body was held, creates no admin account.
func TestSessionClosedAdminCreateAcrossPasswordChange(t *testing.T) {
	e := newEnv(t)
	stolen := e.setupAdmin()
	send := holdRequest(t, e, http.MethodPost, "/api/v1/admin/users",
		map[string]any{"username": "mallory", "password": "mallory-password-1", "isAdmin": true}, stolen)
	own := e.login("admin", adminPassword, false)
	wantStatus(t, own, http.StatusOK)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": adminPassword, "newPassword": "another-password-2"}, withCookie(sessionCookieOf(t, own))), http.StatusNoContent)
	rec := send()
	wantError(t, rec, http.StatusUnauthorized, "unauthenticated")
	if n := e.count(`SELECT count(*) FROM users WHERE username = 'mallory'`); n != 0 {
		t.Errorf("the ended admin session created %d account(s)", n)
	}
}

// coffre-2, finding 1 (under /admin): an admin demoted while their request
// was held creates nothing with the role they lost. Adapted (#352): 403
// forbidden, not 401, as the session lives on.
func TestSessionClosedAdminWriteAcrossDemotion(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	bobID := e.createUser(admin, "bob", true)
	bobRec := e.login("bob", userPassword, false)
	wantStatus(t, bobRec, http.StatusOK)
	bob := sessionCookieOf(t, bobRec)
	send := holdRequest(t, e, http.MethodPost, "/api/v1/admin/users",
		map[string]any{"username": "mallory", "password": "mallory-password-1", "isAdmin": true}, bob)
	wantStatus(t, e.do(http.MethodPatch, userPath(bobID), map[string]any{"isAdmin": false}, withCookie(admin)), http.StatusOK)
	rec := send()
	wantError(t, rec, http.StatusForbidden, "forbidden")
	if n := e.count(`SELECT count(*) FROM users WHERE username = 'mallory'`); n != 0 {
		t.Errorf("a demoted admin's held request created %d account(s)", n)
	}
	// The session itself lives on, without the role.
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(bob)), http.StatusOK)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/admin/users", nil, withCookie(bob)), http.StatusForbidden)
}

// coffre-2, finding 2: /2fa/enable held by a session that the owner's
// password change ended turns nothing on, and the owner's new session
// stays.
func TestSessionClosedTwoFactorEnableAcrossPasswordChange(t *testing.T) {
	e, _, alexID, alex := newTwoFactorEnv(t)
	rec := e.do(http.MethodPost, "/api/v1/auth/2fa/setup", map[string]any{"password": userPassword}, withCookie(alex))
	wantStatus(t, rec, http.StatusOK)
	setup := decodeJSONBody[setupJSON](t, rec)
	send := holdRequest(t, e, http.MethodPost, "/api/v1/auth/2fa/enable", map[string]any{"code": codeAt(t, setup.Secret, e.clock)}, alex)
	own := e.login("alex", userPassword, false)
	wantStatus(t, own, http.StatusOK)
	mine := sessionCookieOf(t, own)
	changed := e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": userPassword, "newPassword": "another-password-2"}, withCookie(mine))
	wantStatus(t, changed, http.StatusNoContent)
	keepRenewed(t, mine, changed) // Adapted (#329): the session is renewed
	held := send()
	wantError(t, held, http.StatusUnauthorized, "unauthenticated")
	if n := e.count(`SELECT count(*) FROM user_totp WHERE user_id = ?`, alexID); n != 0 {
		t.Errorf("two-step sign-in turned on by the ended session")
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/recent", nil, withCookie(mine)), http.StatusOK)
}

// A sign-out ends the requests of its session still in flight (the same
// cookie, held elsewhere).
func TestSessionClosedLogoutEndsHeldRequest(t *testing.T) {
	e, _, alex, _ := alexEnv(t)
	send := holdRequest(t, e, http.MethodPost, "/api/v1/account/tokens", map[string]any{"name": "late", "scope": "read"}, alex)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/auth/logout", nil, withCookie(alex)), http.StatusNoContent)
	wantError(t, send(), http.StatusUnauthorized, "unauthenticated")
	if n := e.count(`SELECT count(*) FROM api_tokens WHERE name = 'late'`); n != 0 {
		t.Errorf("%d token(s) created by a signed-out session", n)
	}
}

// The person's other requests on the session that changes the password end
// too (#329, owner's decision, 2026-11-28): the session is renewed, and a
// copy of its cookie holds the same session; the change itself goes on.
func TestSessionClosedOwnChangeEndsOwnOtherRequests(t *testing.T) {
	e, _, alex, _ := alexEnv(t)
	send := holdRequest(t, e, http.MethodPost, "/api/v1/account/tokens", map[string]any{"name": "mine", "scope": "read"}, alex)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": userPassword, "newPassword": "another-password-2"}, withCookie(alex)), http.StatusNoContent)
	wantError(t, send(), http.StatusUnauthorized, "unauthenticated")
	if n := e.count(`SELECT count(*) FROM api_tokens WHERE name = 'mine'`); n != 0 {
		t.Errorf("%d token(s) created by the renewed session's other request", n)
	}
}

// routes, low 2, and coffre-2, finding 3: a sign-in waiting for its code,
// started with the old password, opens no session after the person
// changed their own password.
func TestSessionClosedOwnPasswordChangeDropsChallenge(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	secret, _ := e.enable(alex)
	e.clock = e.clock.Add(time.Minute)
	token := e.challenge() // someone who knows the old password
	wantStatus(t, e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": userPassword, "newPassword": "another-password-2"}, withCookie(alex)), http.StatusNoContent)
	e.clock = e.clock.Add(time.Minute)
	if rec := e.code(token, codeAt(t, secret, e.clock)); rec.Code == http.StatusOK {
		t.Fatalf("the code step of the old password opened a session after the change: %d", rec.Code)
	}
}

// gatedLogin starts POST /auth/login for alex and holds it inside the hash
// check, after the account was read; release lets it go on, wait returns
// its answer.
func gatedLogin(t *testing.T, e *testEnv) (release func(), wait func() *httptest.ResponseRecorder) {
	t.Helper()
	started, gate := make(chan struct{}), make(chan struct{})
	verify := e.srv.verifyPassword
	once := false
	e.srv.verifyPassword = func(ctx context.Context, password, hash string) (bool, error) {
		if !once && password == userPassword {
			once = true
			close(started)
			<-gate
		}
		return verify(ctx, password, hash)
	}
	body, _ := json.Marshal(map[string]any{"username": "alex", "password": userPassword, "remember": true})
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/auth/login", bytes.NewReader(body))
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); e.h.ServeHTTP(rec, r) }()
	<-started
	return func() { close(gate) }, func() *httptest.ResponseRecorder { <-done; e.srv.verifyPassword = verify; return rec }
}

// coffre-2, finding 4: a sign-in with the old password, whose hash check
// runs while an admin resets the password, opens no session.
func TestSessionClosedLoginAcrossPasswordReset(t *testing.T) {
	e, admin, _, alexID := alexEnv(t)
	before := e.count(`SELECT count(*) FROM sessions WHERE user_id = ?`, alexID)
	release, wait := gatedLogin(t, e)
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"password": "another-password-2"}, withCookie(admin)), http.StatusOK)
	release()
	if rec := wait(); rec.Code == http.StatusOK {
		t.Fatalf("a sign-in with the old password opened a session after the reset")
	}
	if n := e.count(`SELECT count(*) FROM sessions WHERE user_id = ?`, alexID); n != 0 {
		t.Errorf("%d session(s) left (before: %d)", n, before)
	}
}

// coffre-2, finding 4: the same sign-in across a disable opens no session
// that would come back when the account is enabled again.
func TestSessionClosedLoginAcrossDisable(t *testing.T) {
	e, admin, _, alexID := alexEnv(t)
	release, wait := gatedLogin(t, e)
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"disabled": true}, withCookie(admin)), http.StatusOK)
	release()
	if rec := wait(); rec.Code == http.StatusOK {
		t.Fatalf("a sign-in opened a session across the disable")
	}
	if n := e.count(`SELECT count(*) FROM sessions WHERE user_id = ?`, alexID); n != 0 {
		t.Errorf("%d session(s) of the disabled account", n)
	}
}

// coffre-2, finding 3, with a disable: a sign-in waiting for its code
// opens no session once the account was disabled, even enabled again.
func TestSessionClosedChallengeAcrossDisable(t *testing.T) {
	e, admin, alexID, alex := newTwoFactorEnv(t)
	secret, _ := e.enable(alex)
	e.clock = e.clock.Add(time.Minute)
	token := e.challenge()
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"disabled": true}, withCookie(admin)), http.StatusOK)
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"disabled": false}, withCookie(admin)), http.StatusOK)
	e.clock = e.clock.Add(time.Minute)
	if rec := e.code(token, codeAt(t, secret, e.clock)); rec.Code == http.StatusOK {
		t.Fatalf("the code step begun before the disable opened a session")
	}
}
