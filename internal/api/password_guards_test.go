package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/quelquun667/orrby/internal/auth"
)

// The guards of one's own password (#275): races, the tries of reauth, the
// flag at sign-in, and an administrator's own password.

func changeOwn(e *testEnv, c *http.Cookie, current, next string) int {
	rec := e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": current, "newPassword": next}, withCookie(c))
	keepRenewed(e.t, c, rec) // Adapted (#329): a change renews the session
	return rec.Code
}

// The new password is written only while the checked hash is in place, and
// only while the session is still there.
func TestOwnPasswordChangeLosesTheRace(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	id := e.createUser(admin, "alex", false)
	here := sessionCookieOf(t, e.login("alex", userPassword, false))

	// Another change won between the check and the transaction.
	e.srv.passwordCheckedHook = func() {
		e.exec(`UPDATE users SET password_hash = 'other-hash' WHERE id = ?`, id)
	}
	wantError(t, e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": userPassword, "newPassword": "A-new-password-1"}, withCookie(here)),
		http.StatusConflict, "password_changed")
	if n := e.count(`SELECT count(*) FROM users WHERE id = ? AND password_hash = 'other-hash'`, id); n != 1 {
		t.Error("the losing change overwrote the winner")
	}

	// The session ended meanwhile (another change from another session).
	e.srv.passwordCheckedHook = nil
	e.exec(`UPDATE users SET password_hash = (SELECT password_hash FROM users WHERE username = 'admin') WHERE id = ?`, id)
	here = sessionCookieOf(t, e.login("alex", adminPassword, false))
	e.srv.passwordCheckedHook = func() { e.exec(`DELETE FROM sessions WHERE user_id = ?`, id) }
	wantError(t, e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": adminPassword, "newPassword": "A-new-password-1"}, withCookie(here)),
		http.StatusUnauthorized, "unauthenticated")
	e.srv.passwordCheckedHook = nil
	wantStatus(t, e.login("alex", adminPassword, false), http.StatusOK)
}

// Two changes at once from two sessions: exactly one wins, and its password
// is the one in force.
func TestOwnPasswordChangesAtOnce(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	current := userPassword
	for round := range 6 {
		a := sessionCookieOf(t, e.login("alex", current, false))
		b := sessionCookieOf(t, e.login("alex", current, false))
		next := [2]string{fmt.Sprintf("Alpha-password-%d", round), fmt.Sprintf("Bravo-password-%d", round)}
		var codes [2]int
		var wg sync.WaitGroup
		for i, c := range []*http.Cookie{a, b} {
			wg.Go(func() { codes[i] = changeOwn(e, c, current, next[i]) })
		}
		wg.Wait()
		var winner, loser string
		switch {
		case codes[0] == http.StatusNoContent && codes[1] != http.StatusNoContent:
			winner, loser = next[0], next[1]
		case codes[1] == http.StatusNoContent && codes[0] != http.StatusNoContent:
			winner, loser = next[1], next[0]
		default:
			t.Fatalf("round %d: codes %v, want exactly one 204", round, codes)
		}
		current = winner
		wantStatus(t, e.login("alex", current, false), http.StatusOK)
		wantError(t, e.login("alex", loser, false), http.StatusUnauthorized, "invalid_credentials")
	}
}

// A stolen session that guesses wrong is closed once it has used its tries;
// the owner, from another session, is never blocked by it.
func TestReauthClosesAStolenSession(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	owner := sessionCookieOf(t, e.login("alex", userPassword, false))
	thief := sessionCookieOf(t, e.login("alex", userPassword, false))
	for i := range reauthMaxPerSession - 1 {
		if got := changeOwn(e, thief, fmt.Sprintf("guess-%d-password", i), "A-thief-password-1"); got != http.StatusForbidden {
			t.Fatalf("guess %d: %d, want 403", i, got)
		}
	}
	rec := e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": "last-guess-password", "newPassword": "A-thief-password-1"}, withCookie(thief))
	wantError(t, rec, http.StatusUnauthorized, "unauthenticated")
	if c := rec.Result().Cookies(); len(c) == 0 || c[0].MaxAge >= 0 {
		t.Error("the closed session's cookie was not cleared")
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(thief)), http.StatusUnauthorized)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(owner)), http.StatusOK)
	if got := changeOwn(e, owner, userPassword, "An-owner-password-1"); got != http.StatusNoContent {
		t.Errorf("the owner's change: %d, want 204", got)
	}
}

// A right current password is not a try: wrong, wrong, wrong, right, wrong
// leaves the session open (four wrong ones are counted, the fifth would
// close it), and so does the right one that follows.
func TestReauthRightPasswordIsNotATry(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	here := sessionCookieOf(t, e.login("alex", userPassword, false))
	for i := range reauthMaxPerSession - 2 {
		if got := changeOwn(e, here, fmt.Sprintf("guess-%d-password", i), "A-first-password-1"); got != http.StatusForbidden {
			t.Fatalf("guess %d: %d, want 403", i, got)
		}
	}
	if got := changeOwn(e, here, userPassword, "A-first-password-1"); got != http.StatusNoContent {
		t.Fatalf("the right password: %d, want 204", got)
	}
	if got := changeOwn(e, here, "a-wrong-password-9", "A-second-password-1"); got != http.StatusForbidden {
		t.Fatalf("a wrong one after the right one: %d, want 403 (the right one was counted as a try)", got)
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(here)), http.StatusOK)
	if got := changeOwn(e, here, "A-first-password-1", "A-second-password-1"); got != http.StatusNoContent {
		t.Errorf("the right one again: %d, want 204", got)
	}
}

// A swarm of sessions meets the wide cap of the account: 50 wrong passwords
// an hour, then 429 even with the right one.
func TestReauthAccountCap(t *testing.T) {
	e, _, _, alex := newTwoFactorEnv(t)
	// The session's limit as if each guess came from a new session.
	e.srv.reauthBySession = auth.NewLimiter(1000, twoFactorWindow, limiterMaxKeys)
	for range reauthMaxPerUser {
		wantError(t, e.do(http.MethodPost, "/api/v1/auth/2fa/setup", map[string]any{"password": "nope"}, withCookie(alex)),
			http.StatusForbidden, "wrong_password")
	}
	rec := e.do(http.MethodPost, "/api/v1/auth/2fa/setup", map[string]any{"password": userPassword}, withCookie(alex))
	wantError(t, rec, http.StatusTooManyRequests, "rate_limited")
	if got := rec.Header().Get("Retry-After"); got != "3600" {
		t.Errorf("Retry-After = %q, want 3600", got)
	}
}

// A sign-in that checked the old password, landing after a change, never
// flags (nor clears) the new one.
func TestSignInFlagFollowsTheCheckedHash(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	id := e.createUser(admin, "alex", false)
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules",
		map[string]any{"accounts": rule(10, true, false, false, false)}, withCookie(admin)), http.StatusOK)
	stale, err := e.srv.q.GetUserByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE users SET password_hash = 'new-hash' WHERE id = ?`, id)
	e.srv.notePasswordRule(context.Background(), stale, userPassword)
	if n := e.count(`SELECT count(*) FROM users WHERE id = ? AND password_outside_rule_at IS NULL`, id); n != 1 {
		t.Error("a sign-in with the old password flagged the new one")
	}
	// Clearing: a relaxed rule, the new password flagged, an old sign-in.
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules",
		map[string]any{"accounts": rule(10, false, false, false, false)}, withCookie(admin)), http.StatusOK)
	e.exec(`UPDATE users SET password_outside_rule_at = 5 WHERE id = ?`, id)
	stale.PasswordOutsideRuleAt = sql.NullInt64{Int64: 5, Valid: true}
	e.srv.notePasswordRule(context.Background(), stale, userPassword)
	if n := e.count(`SELECT count(*) FROM users WHERE id = ? AND password_outside_rule_at = 5`, id); n != 1 {
		t.Error("a sign-in with the old password cleared the new one's flag")
	}
}

// A rule that cannot be read never fails the person's own view: the flag
// stays false. The administration still reports the error.
func TestUnreadableRuleNeverFailsOwnView(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	u, err := e.srv.q.GetUserByID(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	u.PasswordOutsideRuleAt = sql.NullInt64{Int64: 5, Valid: true}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var j userJSON
	err = fillUserPassword(ctx, e.srv.q, u, &j, false)
	var soft *softFillError
	if !errors.As(err, &soft) || j.PasswordChangeAsked {
		t.Errorf("own view: err = %v, asked = %v; want a soft error and false", err, j.PasswordChangeAsked)
	}
	if err := fillUserPassword(ctx, e.srv.q, u, &j, true); err == nil || errors.As(err, &soft) {
		t.Errorf("administration: err = %v, want a plain error", err)
	}
}

// An administrator never sets their own password through the
// administration: 403, the password unchanged.
func TestAdminOwnPasswordGoesThroughAccount(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	wantError(t, e.do(http.MethodPatch, userPath(1), map[string]any{"password": "A-new-password-1"}, withCookie(admin)),
		http.StatusForbidden, "forbidden")
	wantStatus(t, e.login("admin", adminPassword, false), http.StatusOK)
	// Other fields of one's own account still go through.
	wantStatus(t, e.do(http.MethodPatch, userPath(1), map[string]any{"linkPermission": "allowed"}, withCookie(admin)), http.StatusOK)
	if adminMayResetPassword(1, 1) || !adminMayResetPassword(1, 2) {
		t.Error("adminMayResetPassword: own id allowed or another refused")
	}
}
