package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// The password rules and one's own password (#275).

func decodeRules(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("decode rules: %v", err)
	}
	return v
}

func rule(min int, upper, lower, digit, special bool) map[string]any {
	return map[string]any{"minLength": min, "upper": upper, "lower": lower, "digit": digit, "special": special}
}

func TestPasswordRulesRoutes(t *testing.T) {
	e := newEnv(t)
	// Read before any session: the setup and the sign-in need it.
	rec := e.do(http.MethodGet, "/api/v1/auth/password-rules", nil)
	wantStatus(t, rec, http.StatusOK)
	const defaults = `{"accounts":{"minLength":10,"minKinds":0,"upper":false,"lower":false,"digit":false,"special":false},` +
		`"links":{"minLength":8,"minKinds":0,"upper":true,"lower":true,"digit":true,"special":true},"flagOutsideRule":true}`
	if got := rec.Body.String(); got != defaults+"\n" && got != defaults {
		t.Errorf("defaults = %s", got)
	}

	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	alex := sessionCookieOf(t, e.login("alex", userPassword, false))
	wantError(t, e.do(http.MethodGet, "/api/v1/admin/password-rules", nil), http.StatusUnauthorized, "unauthenticated")
	wantError(t, e.do(http.MethodGet, "/api/v1/admin/password-rules", nil, withCookie(alex)), http.StatusForbidden, "forbidden")
	wantError(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules", map[string]any{"flagOutsideRule": false},
		withCookie(alex)), http.StatusForbidden, "forbidden")
	wantStatus(t, e.do(http.MethodGet, "/api/v1/admin/password-rules", nil, withCookie(admin)), http.StatusOK)

	patch := func(body any) []byte {
		rec := e.do(http.MethodPatch, "/api/v1/admin/password-rules", body, withCookie(admin))
		return rec.Body.Bytes()
	}
	for name, c := range map[string]struct {
		body  map[string]any
		field string
		code  string
	}{
		"too short":     {map[string]any{"accounts": rule(7, false, false, false, false)}, "accounts.minLength", "invalid"},
		"too long":      {map[string]any{"links": rule(129, true, true, true, true)}, "links.minLength", "invalid"},
		"not whole":     {map[string]any{"accounts": map[string]any{"minLength": 12}}, "accounts.upper", "required"},
		"no min length": {map[string]any{"links": map[string]any{"upper": true, "lower": true, "digit": true, "special": true}}, "links.minLength", "required"},
	} {
		rec := e.do(http.MethodPatch, "/api/v1/admin/password-rules", c.body, withCookie(admin))
		if d := wantError(t, rec, http.StatusUnprocessableEntity, "validation"); d.Fields[c.field] != c.code {
			t.Errorf("%s: fields = %v, want %s %s", name, d.Fields, c.field, c.code)
		}
	}
	if n := e.count(`SELECT count(*) FROM settings WHERE key GLOB 'password_*'`); n != 0 {
		t.Fatalf("a refused change wrote %d keys", n)
	}
	wantError(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules", map[string]any{"other": 1}, withCookie(admin)),
		http.StatusBadRequest, "bad_request")

	got := decodeRules(t, patch(map[string]any{"accounts": rule(12, true, false, true, false), "flagOutsideRule": false}))
	acc := got["accounts"].(map[string]any)
	if acc["minLength"] != 12.0 || acc["upper"] != true || acc["lower"] != false || got["flagOutsideRule"] != false {
		t.Errorf("after the change = %v", got)
	}
	// The links' rule was not sent: it stays.
	if links := got["links"].(map[string]any); links["minLength"] != 8.0 || links["special"] != true {
		t.Errorf("links changed: %v", links)
	}
	rec = e.do(http.MethodGet, "/api/v1/auth/password-rules", nil)
	if again := decodeRules(t, rec.Body.Bytes()); again["accounts"].(map[string]any)["minLength"] != 12.0 {
		t.Errorf("GET after PATCH = %v", again)
	}
}

func TestPasswordRuleAppliesToAdminAndLinks(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	id := e.createUser(admin, "alex", false)
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules",
		map[string]any{"accounts": rule(16, true, false, false, false)}, withCookie(admin)), http.StatusOK)

	rec := e.do(http.MethodPatch, userPath(id), map[string]any{"password": "lowercase-only-1"}, withCookie(admin))
	if d := wantError(t, rec, http.StatusUnprocessableEntity, "validation"); d.Fields["password"] != "weak" {
		t.Errorf("reset fields = %v", d.Fields)
	}
	rec = e.do(http.MethodPatch, userPath(id), map[string]any{"password": "Short-1"}, withCookie(admin))
	if d := wantError(t, rec, http.StatusUnprocessableEntity, "validation"); d.Fields["password"] != "too_short" {
		t.Errorf("reset fields = %v", d.Fields)
	}
	rec = e.do(http.MethodPost, "/api/v1/admin/users",
		map[string]any{"username": "sam", "password": "lowercase-only-1"}, withCookie(admin))
	if d := wantError(t, rec, http.StatusUnprocessableEntity, "validation"); d.Fields["password"] != "weak" {
		t.Errorf("create fields = %v", d.Fields)
	}
	// A reset that follows the rule clears the flag and dates the change.
	e.exec(`UPDATE users SET password_outside_rule_at = 5 WHERE id = ?`, id)
	wantStatus(t, e.do(http.MethodPatch, userPath(id), map[string]any{"password": "Upper-case-pass-1"}, withCookie(admin)), http.StatusOK)
	if n := e.count(`SELECT count(*) FROM users WHERE id = ? AND password_outside_rule_at IS NULL AND password_changed_at > 0`, id); n != 1 {
		t.Error("a reset did not clear the flag or date the change")
	}
}

func TestSignInFlagsAnOlderPassword(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	id := e.createUser(admin, "alex", false)
	// userPassword has no upper-case letter: once the rule asks for one, it is
	// outside it, but the sign-in still works.
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules",
		map[string]any{"accounts": rule(10, true, false, false, false)}, withCookie(admin)), http.StatusOK)
	rec := e.login("alex", userPassword, false)
	wantStatus(t, rec, http.StatusOK)
	if u := decodeUser(t, rec); !u.PasswordChangeAsked {
		t.Error("the sign-in did not ask for a change")
	}
	alex := sessionCookieOf(t, rec)
	if n := e.count(`SELECT count(*) FROM users WHERE id = ? AND password_outside_rule_at IS NOT NULL`, id); n != 1 {
		t.Fatal("the flag was not recorded")
	}
	if u := decodeUser(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex))); !u.PasswordChangeAsked {
		t.Error("GET /auth/me does not ask for a change")
	}
	// The administration sees it.
	var list struct {
		Users []userJSON `json:"users"`
	}
	if err := json.NewDecoder(e.do(http.MethodGet, "/api/v1/admin/users", nil, withCookie(admin)).Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	for _, u := range list.Users {
		if u.PasswordChangeAsked != (u.ID == id) {
			t.Errorf("user %d passwordChangeAsked = %v", u.ID, u.PasswordChangeAsked)
		}
	}
	// The server may stop asking: the date stays, the question goes.
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules", map[string]any{"flagOutsideRule": false}, withCookie(admin)), http.StatusOK)
	if u := decodeUser(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex))); u.PasswordChangeAsked {
		t.Error("asked while the server does not ask")
	}
	// A relaxed rule clears the date at the next sign-in.
	wantStatus(t, e.do(http.MethodPatch, "/api/v1/admin/password-rules",
		map[string]any{"accounts": rule(10, false, false, false, false), "flagOutsideRule": true}, withCookie(admin)), http.StatusOK)
	wantStatus(t, e.login("alex", userPassword, false), http.StatusOK)
	if n := e.count(`SELECT count(*) FROM users WHERE id = ? AND password_outside_rule_at IS NULL`, id); n != 1 {
		t.Error("a relaxed rule did not clear the flag")
	}
}

func TestChangeOwnPassword(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	id := e.createUser(admin, "alex", false)
	here := sessionCookieOf(t, e.login("alex", userPassword, false))
	other := sessionCookieOf(t, e.login("alex", userPassword, false))
	e.exec(`INSERT INTO api_tokens (user_id, name, token_hash, scope, created_at, expires_at)
		VALUES (?, 'sync', randomblob(32), 'read', 1, 1000)`, id)
	e.exec(`UPDATE users SET password_outside_rule_at = 5 WHERE id = ?`, id)
	change := func(current, next string, c ...reqOpt) int {
		return e.do(http.MethodPost, "/api/v1/account/password",
			map[string]any{"currentPassword": current, "newPassword": next}, c...).Code
	}

	if got := change(userPassword, "A-new-password-1"); got != http.StatusUnauthorized {
		t.Errorf("without a session: %d", got)
	}
	rec := e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": userPassword, "newPassword": "short"}, withCookie(here))
	if d := wantError(t, rec, http.StatusUnprocessableEntity, "validation"); d.Fields["newPassword"] != "too_short" {
		t.Errorf("fields = %v", d.Fields)
	}
	wantError(t, e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": "not-the-password", "newPassword": "A-new-password-1"}, withCookie(here)),
		http.StatusForbidden, "wrong_password")
	if n := e.count(`SELECT count(*) FROM api_tokens WHERE revoked_at IS NULL`); n != 1 {
		t.Fatal("a refused change revoked the token")
	}

	changed := e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": userPassword, "newPassword": "A-new-password-1"}, withCookie(here))
	if changed.Code != http.StatusNoContent {
		t.Fatalf("change: %d", changed.Code)
	}
	keepRenewed(t, here, changed) // Adapted (#329): the session is renewed
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(here)), http.StatusOK)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(other)), http.StatusUnauthorized)
	if n := e.count(`SELECT count(*) FROM api_tokens WHERE revoked_at IS NULL`); n != 0 {
		t.Error("the change did not revoke the account's tokens")
	}
	if n := e.count(`SELECT count(*) FROM users WHERE id = ? AND password_outside_rule_at IS NULL AND password_changed_at > 0`, id); n != 1 {
		t.Error("the change did not clear the flag or date itself")
	}
	wantError(t, e.login("alex", userPassword, false), http.StatusUnauthorized, "invalid_credentials")
	wantStatus(t, e.login("alex", "A-new-password-1", false), http.StatusOK)

	// Wrong current passwords are limited: the session that uses its tries
	// is closed (owner's decision, 2026-11-25).
	closed := false
	for range 30 {
		if change("wrong-password-x", "A-new-password-2", withCookie(here)) == http.StatusUnauthorized {
			closed = true
			break
		}
	}
	if !closed {
		t.Error("wrong current passwords are not limited")
	}
	here = sessionCookieOf(t, e.login("alex", "A-new-password-1", false))

	// A directory account has no password here.
	e.exec(`UPDATE users SET source = 'ldap', external_id = 'cn=alex', password_hash = NULL WHERE id = ?`, id)
	wantError(t, e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": "A-new-password-1", "newPassword": "A-new-password-3"}, withCookie(here)),
		http.StatusConflict, "not_local")
}
