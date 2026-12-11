package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/quelquun667/orrby/internal/auth"
)

// An account's password is refused when it holds the username or is one of
// the most used passwords, on the four routes that set one (owner's
// decision, 2026-12-08). Fields of the codes: the browser shows them.

func wantPasswordField(t *testing.T, rec *httptest.ResponseRecorder, name, field, want string) {
	t.Helper()
	if d := wantError(t, rec, http.StatusUnprocessableEntity, "validation"); d.Fields[field] != want {
		t.Errorf("%s: fields = %v, want %s = %s", name, d.Fields, field, want)
	}
}

func TestAccountPasswordSetupRefusesWeak(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct{ name, pw, want string }{
		{"common", "azertyuiop", auth.FieldCommon},
		{"common upper case", "MotDePasse", auth.FieldCommon},
		{"username", "the-Admin-of-here", auth.FieldHasUsername},
		{"repetitive", "abababababab", auth.FieldRepetitive},
	} {
		body := setupBody("admin")
		body["admin"] = map[string]any{"username": "admin", "password": c.pw}
		wantPasswordField(t, e.do(http.MethodPost, "/api/v1/setup", body), c.name, "admin.password", c.want)
	}
	if n := e.count(`SELECT count(*) FROM users`); n != 0 {
		t.Fatalf("%d accounts after refused setups", n)
	}
	e.setupAdmin()
}

func TestAccountPasswordAdminRefusesWeak(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	// Creation: the name asked for.
	for _, c := range []struct{ name, user, pw, want string }{
		{"create common", "sam", "azertyuiop", auth.FieldCommon},
		{"create digits", "sam", "1234567890", auth.FieldCommon},
		{"create username", "sam", "keys-of-SAM-2026", auth.FieldHasUsername},
	} {
		wantPasswordField(t, e.do(http.MethodPost, "/api/v1/admin/users",
			map[string]any{"username": c.user, "password": c.pw, "isAdmin": false}, withCookie(admin)), c.name, "password", c.want)
	}
	// The same password is fine for another name.
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/users",
		map[string]any{"username": "kim", "password": "keys-of-SAM-2026", "isAdmin": false}, withCookie(admin)), http.StatusCreated) //nolint:gosec // a test password

	// Reset: the account's own name, not the administrator's.
	id := e.createUser(admin, "alex", false)
	wantPasswordField(t, e.do(http.MethodPatch, userPath(id), map[string]any{"password": "motdepasse"}, withCookie(admin)),
		"reset common", "password", auth.FieldCommon)
	wantPasswordField(t, e.do(http.MethodPatch, userPath(id), map[string]any{"password": "new-key-for-alex"}, withCookie(admin)),
		"reset username", "password", auth.FieldHasUsername)
	wantStatus(t, e.do(http.MethodPatch, userPath(id), map[string]any{"password": "new-key-for-admin"}, withCookie(admin)), http.StatusOK) //nolint:gosec // a test password
	wantStatus(t, e.login("alex", "new-key-for-admin", false), http.StatusOK)
	// A reset of an account that is not there stays a 404.
	wantError(t, e.do(http.MethodPatch, userPath(999), map[string]any{"password": "Velvet-harbor-42"}, withCookie(admin)),
		http.StatusNotFound, "not_found")
}

func TestAccountPasswordOwnChangeRefusesWeak(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	e.createUser(admin, "alex", false)
	here := sessionCookieOf(t, e.login("alex", userPassword, false))
	for _, c := range []struct{ name, pw, want string }{
		{"common", "azertyuiop", auth.FieldCommon},
		{"username", "ALEX-and-more-1", auth.FieldHasUsername},
	} {
		wantPasswordField(t, e.do(http.MethodPost, "/api/v1/account/password",
			map[string]any{"currentPassword": userPassword, "newPassword": c.pw}, withCookie(here)), c.name, "newPassword", c.want)
	}
	wantStatus(t, e.login("alex", userPassword, false), http.StatusOK)
}

// A server that comes from 1.7.0, with an account whose password is now
// refused, still lets it sign in, and does not flag it.
func TestAccountPasswordAlreadySetKeepsWorking(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	id := e.createUser(admin, "alex", false)
	hash, err := auth.HashPassword(context.Background(), "azertyuiop", auth.DefaultParams)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE users SET password_hash = ? WHERE id = ?`, hash, id)
	wantStatus(t, e.login("alex", "azertyuiop", false), http.StatusOK)
	if n := e.count(`SELECT count(*) FROM users WHERE id = ? AND password_outside_rule_at IS NULL`, id); n != 1 {
		t.Error("an old common password was flagged at sign-in")
	}
}
