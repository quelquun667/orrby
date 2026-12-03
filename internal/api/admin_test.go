package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/storage"
)

func hashOf(c *http.Cookie) []byte { return auth.HashSessionToken(c.Value) }

func TestAdminRoutesNeedAnAdmin(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)
	alex := sessionCookieOf(t, e.login("alex", userPassword, false))

	routes := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/admin/users", nil},
		{http.MethodPost, "/api/v1/admin/users", map[string]any{"username": "bob", "password": userPassword, "isAdmin": true}},
		{http.MethodPatch, userPath(alexID), map[string]any{"isAdmin": true}},
		{http.MethodDelete, userPath(alexID), nil},
	}
	for _, r := range routes {
		wantError(t, e.do(r.method, r.path, r.body), http.StatusUnauthorized, "unauthenticated")
		wantError(t, e.do(r.method, r.path, r.body, withCookie(alex)), http.StatusForbidden, "forbidden")
	}
	if n := e.count("SELECT count(*) FROM users WHERE username = 'bob' OR (id = ? AND is_admin = 1)", alexID); n != 0 {
		t.Error("a refused request changed users")
	}

	rec := e.do(http.MethodGet, "/api/v1/admin/users", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	var list struct{ Users []userJSON }
	if err := json.NewDecoder(rec.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if len(list.Users) != 2 || list.Users[0].Username != "admin" || list.Users[1].Username != "alex" {
		t.Errorf("users = %+v", list.Users)
	}
}

func TestCreateUser(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()

	rec := e.do(http.MethodPost, "/api/v1/admin/users",
		map[string]any{"username": "boss", "password": userPassword, "isAdmin": true}, withCookie(admin))
	wantStatus(t, rec, http.StatusCreated)
	boss := decodeUser(t, rec)
	if !boss.IsAdmin || boss.Source != "local" || boss.LastLoginAt != nil {
		t.Errorf("created = %+v", boss)
	}
	if n := e.count("SELECT count(*) FROM spaces WHERE type = 'managed' AND owner_id = ?", boss.ID); n != 1 {
		t.Error("no personal space for the new user")
	}
	wantStatus(t, e.login("boss", userPassword, false), http.StatusOK)

	// Unique ignoring case, including accounts created elsewhere.
	e.exec("INSERT INTO users (username, password_hash) VALUES ('Carol', NULL)")
	for _, name := range []string{"boss", "carol"} {
		got := wantError(t, e.do(http.MethodPost, "/api/v1/admin/users",
			map[string]any{"username": name, "password": userPassword, "isAdmin": false}, withCookie(admin)),
			http.StatusUnprocessableEntity, "validation")
		if got.Fields["username"] != "taken" {
			t.Errorf("%s: fields = %v, want username taken", name, got.Fields)
		}
	}

	got := wantError(t, e.do(http.MethodPost, "/api/v1/admin/users",
		map[string]any{"username": "Bad Name", "password": "short"}, withCookie(admin)),
		http.StatusUnprocessableEntity, "validation")
	want := map[string]string{"username": "invalid", "password": "too_short", "isAdmin": "required"}
	if len(got.Fields) != 3 || got.Fields["username"] != want["username"] ||
		got.Fields["password"] != want["password"] || got.Fields["isAdmin"] != want["isAdmin"] {
		t.Errorf("fields = %v, want %v", got.Fields, want)
	}
}

func TestSelfActionAndLastAdmin(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	adminID := int64(1)
	selfChanges := []struct {
		method string
		body   any
	}{
		{http.MethodPatch, map[string]any{"isAdmin": false}},
		{http.MethodPatch, map[string]any{"disabled": true}},
		{http.MethodDelete, nil},
	}

	// The contract: acting on oneself is self_action, checked before
	// last_admin, even for the last enabled admin.
	for _, tc := range selfChanges {
		wantError(t, e.do(tc.method, userPath(adminID), tc.body, withCookie(admin)), http.StatusConflict, "self_action")
	}

	// With a second admin: still not on oneself.
	bossID := e.createUser(admin, "boss", true)
	for _, tc := range selfChanges {
		wantError(t, e.do(tc.method, userPath(adminID), tc.body, withCookie(admin)), http.StatusConflict, "self_action")
	}
	// Harmless self updates pass.
	wantStatus(t, e.do(http.MethodPatch, userPath(adminID), map[string]any{"isAdmin": true, "disabled": false}, withCookie(admin)),
		http.StatusOK)

	// Demoting the other admin is fine; then admin is the last one again.
	rec := e.do(http.MethodPatch, userPath(bossID), map[string]any{"isAdmin": false}, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if u := decodeUser(t, rec); u.IsAdmin {
		t.Error("boss is still an admin")
	}
	wantError(t, e.do(http.MethodDelete, userPath(adminID), nil, withCookie(admin)), http.StatusConflict, "self_action")

	// last_admin: two admins, one disabled, and the actor is never the
	// target. The API only lets enabled admins act, so the guard is called
	// directly with the disabled admin as the actor.
	e.exec("UPDATE users SET is_admin = 1, disabled = 1 WHERE id = ?", bossID)
	boss, err := e.srv.q.GetUserByID(t.Context(), bossID)
	if err != nil {
		t.Fatal(err)
	}
	target, err := e.srv.q.GetUserByID(t.Context(), adminID)
	if err != nil {
		t.Fatal(err)
	}
	if err := guardAdminChange(t.Context(), e.srv.q, boss, target); !errors.Is(err, errLastAdmin) {
		t.Errorf("guardAdminChange(last enabled admin) = %v, want last_admin", err)
	}
	// The disabled admin is not the last enabled one.
	if err := guardAdminChange(t.Context(), e.srv.q, target, boss); err != nil {
		t.Errorf("guardAdminChange(disabled admin) = %v, want nil", err)
	}
	if n := e.count("SELECT count(*) FROM users WHERE id = ? AND is_admin = 1 AND disabled = 0", adminID); n != 1 {
		t.Error("the admin lost their role")
	}
}

func TestUpdateUser(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)

	wantError(t, e.do(http.MethodPatch, userPath(999), map[string]any{"disabled": true}, withCookie(admin)), http.StatusNotFound, "not_found")
	wantError(t, e.do(http.MethodPatch, "/api/v1/admin/users/abc", map[string]any{}, withCookie(admin)), http.StatusNotFound, "not_found")
	got := wantError(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"password": "short"}, withCookie(admin)),
		http.StatusUnprocessableEntity, "validation")
	if got.Fields["password"] != "too_short" {
		t.Errorf("fields = %v", got.Fields)
	}

	e.exec("INSERT INTO users (username, source, external_id) VALUES ('sam', 'ldap', 'uid=sam')")
	got = wantError(t, e.do(http.MethodPatch, userPath(alexID+1), map[string]any{"password": userPassword + "x"}, withCookie(admin)),
		http.StatusUnprocessableEntity, "validation")
	if got.Fields["password"] != "invalid" {
		t.Errorf("directory user password: fields = %v", got.Fields)
	}

	rec := e.do(http.MethodPatch, userPath(alexID), map[string]any{"isAdmin": true}, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if u := decodeUser(t, rec); !u.IsAdmin || u.Disabled {
		t.Errorf("after promotion: %+v", u)
	}
}

func TestDisableAndPasswordResetEndSessions(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)
	alex := sessionCookieOf(t, e.login("alex", userPassword, true))
	adminOther := sessionCookieOf(t, e.login("admin", adminPassword, false))

	rec := e.do(http.MethodPatch, userPath(alexID), map[string]any{"disabled": true}, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	if u := decodeUser(t, rec); !u.Disabled {
		t.Error("alex is not disabled")
	}
	wantError(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex)), http.StatusUnauthorized, "unauthenticated")
	if n := e.count("SELECT count(*) FROM sessions WHERE user_id = ?", alexID); n != 0 {
		t.Errorf("%d sessions left for the disabled user", n)
	}
	// Re-enabling does not bring the old session back. Other users keep theirs.
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"disabled": false}, withCookie(admin)), http.StatusOK)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex)), http.StatusUnauthorized)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(adminOther)), http.StatusOK)

	// A password reset ends the sessions too.
	alex = sessionCookieOf(t, e.login("alex", userPassword, false))
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"password": "brand-new-password"}, withCookie(admin)),
		http.StatusOK)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex)), http.StatusUnauthorized)
	wantStatus(t, e.login("alex", userPassword, false), http.StatusUnauthorized)
	wantStatus(t, e.login("alex", "brand-new-password", false), http.StatusOK)
}

func TestOwnPasswordResetKeepsCurrentSession(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	other := sessionCookieOf(t, e.login("admin", adminPassword, true))
	alexID := e.createUser(admin, "alex", false)
	alex := sessionCookieOf(t, e.login("alex", userPassword, false))

	// One's own password goes through Account, with the current one (owner's
	// decision, 2026-11-25), never through the administration.
	wantError(t, e.do(http.MethodPatch, userPath(1), map[string]any{"password": "brand-new-password"}, withCookie(admin)),
		http.StatusForbidden, "forbidden")
	rec := e.do(http.MethodPost, "/api/v1/account/password",
		map[string]any{"currentPassword": adminPassword, "newPassword": "brand-new-password"}, withCookie(admin))
	wantStatus(t, rec, http.StatusNoContent)
	keepRenewed(t, admin, rec) // Adapted (#329): the session is renewed
	// The admin stays logged in here; their other sessions end.
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(admin)), http.StatusOK)
	wantError(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(other)), http.StatusUnauthorized, "unauthenticated")
	if n := e.count("SELECT count(*) FROM sessions WHERE user_id = 1"); n != 1 {
		t.Errorf("%d admin sessions, want 1", n)
	}
	wantStatus(t, e.login("admin", "brand-new-password", false), http.StatusOK)

	// Another user's reset still ends all of theirs.
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"password": "brand-new-password"}, withCookie(admin)),
		http.StatusOK)
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex)), http.StatusUnauthorized)
	if n := e.count("SELECT count(*) FROM sessions WHERE user_id = ?", alexID); n != 0 {
		t.Errorf("%d sessions left for alex, want 0", n)
	}
}

func TestDisabledUserSessionRefused(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)
	alex := sessionCookieOf(t, e.login("alex", userPassword, false))

	// Disabled behind the API's back: the session still exists, but is refused.
	e.exec("UPDATE users SET disabled = 1 WHERE id = ?", alexID)
	wantError(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex)), http.StatusUnauthorized, "unauthenticated")

	// Same for a disabled admin on admin routes.
	e.exec("UPDATE users SET is_admin = 1 WHERE id = ?", alexID)
	wantError(t, e.do(http.MethodGet, "/api/v1/admin/users", nil, withCookie(alex)), http.StatusUnauthorized, "unauthenticated")
}

func TestDeleteUser(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)
	alex := sessionCookieOf(t, e.login("alex", userPassword, false))

	// usedBytes counts the files of the personal space, trash included
	// (trashed files still take disk space until the trash is emptied).
	e.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size)
		SELECT 'n1', id, 'a.txt', 0, 100 FROM spaces WHERE owner_id = ?`, alexID)
	e.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, deleted_at)
		SELECT 'n2', id, 'b.txt', 0, 50, 1 FROM spaces WHERE owner_id = ?`, alexID)
	rec := e.do(http.MethodGet, "/api/v1/admin/users", nil, withCookie(admin))
	var list struct{ Users []userJSON }
	if err := json.NewDecoder(rec.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if len(list.Users) != 2 || list.Users[1].UsedBytes != 150 || list.Users[0].UsedBytes != 0 {
		t.Errorf("users = %+v, want alex using 150 bytes", list.Users)
	}
	rec = e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex))
	if u := decodeUser(t, rec); u.UsedBytes != 150 {
		t.Errorf("me.usedBytes = %d, want 150", u.UsedBytes)
	}

	wantStatus(t, e.do(http.MethodDelete, userPath(alexID), nil, withCookie(admin)), http.StatusNoContent)
	for query, want := range map[string]int{
		"SELECT count(*) FROM users WHERE id = ?":                                             0,
		"SELECT count(*) FROM spaces WHERE owner_id = ?":                                      0,
		"SELECT count(*) FROM sessions WHERE user_id = ?":                                     0,
		"SELECT count(*) FROM nodes WHERE id IN ('n1', 'n2') AND ? > 0":                       0,
		"SELECT count(*) FROM acl_entries WHERE principal_type = 'user' AND principal_id = ?": 0,
	} {
		if n := e.count(query, alexID); n != want {
			t.Errorf("%s = %d, want %d", query, n, want)
		}
	}
	wantStatus(t, e.do(http.MethodGet, "/api/v1/auth/me", nil, withCookie(alex)), http.StatusUnauthorized)
	wantError(t, e.do(http.MethodDelete, userPath(alexID), nil, withCookie(admin)), http.StatusNotFound, "not_found")
	if n := e.count("SELECT count(*) FROM spaces WHERE owner_id = 1"); n != 1 {
		t.Error("the admin's space was touched")
	}
}

// Deleting a user deletes the blobs of their personal space, trash included,
// and leaves other users' blobs alone.
func TestDeleteUserDeletesBlobs(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)
	ctx := t.Context()
	const live, trashed, other = "11111111-1111-4111-8111-111111111111",
		"22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
	for _, key := range []string{live, trashed, other} {
		if _, err := e.srv.storage.Put(ctx, key, strings.NewReader("data")); err != nil {
			t.Fatal(err)
		}
	}
	e.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key)
		SELECT 'a1', id, 'a.txt', 0, 4, ? FROM spaces WHERE owner_id = ?`, live, alexID)
	e.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key, deleted_at)
		SELECT 'a2', id, 'b.txt', 0, 4, ?, 1 FROM spaces WHERE owner_id = ?`, trashed, alexID)
	e.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key)
		SELECT 'o1', id, 'c.txt', 0, 4, ? FROM spaces WHERE owner_id = (SELECT id FROM users WHERE username = 'admin')`, other)

	wantStatus(t, e.do(http.MethodDelete, userPath(alexID), nil, withCookie(admin)), http.StatusNoContent)
	for _, key := range []string{live, trashed} {
		if _, err := e.srv.storage.Stat(ctx, key); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("blob %s after deleting its owner: %v, want ErrNotFound", key, err)
		}
	}
	if _, err := e.srv.storage.Stat(ctx, other); err != nil {
		t.Errorf("the admin's blob is gone: %v", err)
	}
}
