package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// GET /admin/users/{id}/shares counts what an account shares, for the
// warning before it is deleted: objects, and the distinct enabled
// accounts they reach (the owner and the turned-off left out). Only
// administrators read it; a token never does.
func TestUserSharesRoute(t *testing.T) {
	e, admin, alex, alexID := alexEnv(t)
	samID := e.createUser(admin, "sam", false)
	kimID := e.createUser(admin, "kim", false)
	louID := e.createUser(admin, "lou", false)
	e.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, louID)
	e.exec(`INSERT INTO groups (id, name) VALUES (7, 'Club')`)
	e.exec(`INSERT INTO group_members (group_id, user_id) VALUES (7, ?), (7, ?), (7, ?)`, samID, kimID, alexID)
	share := func(addon, object string, owner int64, ptype string, pid int64, level string) {
		e.exec(`INSERT INTO addon_shares (addon_id, object_id, owner_id, principal_type, principal_id, level, created_at)
			VALUES (?, ?, ?, ?, ?, ?, 0)`, addon, object, owner, ptype, pid, level)
	}
	// alex shares a calendar with sam, a list with the group (sam, kim and
	// alex itself) and with turned-off lou; sam shares one with alex.
	share("calendar", "cal1", alexID, "user", samID, "read")
	share("reminders", "list1", alexID, "group", 7, "edit")
	share("reminders", "list1", alexID, "user", louID, "read")
	share("calendar", "cal2", samID, "user", alexID, "edit")

	get := func(id int64, opts ...reqOpt) userSharesJSON {
		t.Helper()
		rec := e.do(http.MethodGet, userPath(id)+"/shares", nil, opts...)
		wantStatus(t, rec, http.StatusOK)
		var got userSharesJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := get(alexID, withCookie(admin)); got != (userSharesJSON{Objects: 2, People: 2}) {
		t.Errorf("alex = %+v, want 2 objects reaching 2 people (sam and kim)", got)
	}
	if got := get(samID, withCookie(admin)); got != (userSharesJSON{Objects: 1, People: 1}) {
		t.Errorf("sam = %+v, want 1 object reaching 1 person (alex)", got)
	}
	if got := get(kimID, withCookie(admin)); got != (userSharesJSON{}) {
		t.Errorf("kim shares nothing: %+v", got)
	}
	// The body is exactly the two counts, as the web reads it.
	rec := e.do(http.MethodGet, userPath(alexID)+"/shares", nil, withCookie(admin))
	if got := rec.Body.String(); got != "{\"objects\":2,\"people\":2}\n" && got != "{\"objects\":2,\"people\":2}" {
		t.Errorf("body = %q", got)
	}

	// An unknown account and an id that is not one: 404, as PATCH.
	wantError(t, e.do(http.MethodGet, userPath(9999)+"/shares", nil, withCookie(admin)), http.StatusNotFound, "not_found")
	wantError(t, e.do(http.MethodGet, "/api/v1/admin/users/abc/shares", nil, withCookie(admin)), http.StatusNotFound, "not_found")

	// Not an administrator: refused, whoever the account is. Not signed in:
	// 401.
	wantError(t, e.do(http.MethodGet, userPath(alexID)+"/shares", nil, withCookie(alex)), http.StatusForbidden, "forbidden")
	wantError(t, e.do(http.MethodGet, userPath(alexID)+"/shares", nil), http.StatusUnauthorized, "unauthenticated")
	// A token of an administrator never reads it (the /admin area).
	tok := e.newToken(admin, "read")
	wantError(t, e.do(http.MethodGet, userPath(alexID)+"/shares", nil, bearer(tok.Secret)), http.StatusForbidden, "token_not_allowed")
}
