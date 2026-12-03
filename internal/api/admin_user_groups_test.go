package api

import (
	"net/http"
	"slices"
	"testing"
)

// The hook of #272 in updateUser (admin_user_groups.go): `groupIds` is the
// whole list of the person's local groups.
func TestUpdateUserGroups(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)
	e.exec(`INSERT INTO groups (id, name) VALUES (1, 'RH'), (2, 'Compta'), (3, 'IT')`)
	e.exec(`INSERT INTO groups (id, name, source, external_id) VALUES (9, 'AD-Staff', 'ldap', 'cn=staff')`)
	e.exec(`INSERT INTO group_members (group_id, user_id) VALUES (3, ?), (9, ?)`, alexID, alexID)

	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"groupIds": []int{1, 2}}, withCookie(admin)), http.StatusOK)
	if got := e.count("SELECT count(*) FROM group_members WHERE user_id = ? AND group_id IN (1, 2)", alexID); got != 2 {
		t.Errorf("alex is in %d of RH and Compta, want 2", got)
	}
	if e.count("SELECT count(*) FROM group_members WHERE user_id = ? AND group_id = 3", alexID) != 0 {
		t.Error("IT, left out of the list, kept alex")
	}
	if e.count("SELECT count(*) FROM group_members WHERE user_id = ? AND group_id = 9", alexID) != 1 {
		t.Error("a directory group lost alex: its members come from the directory")
	}

	// The administration reads them back; the person's own view does not.
	rec := e.do(http.MethodGet, "/api/v1/admin/users", nil, withCookie(admin))
	wantStatus(t, rec, http.StatusOK)
	users := decodeJSONBody[struct{ Users []userJSON }](t, rec).Users
	for _, u := range users {
		if u.ID == alexID && !slices.Equal(u.GroupIDs, []int64{9, 2, 1}) {
			t.Errorf("groupIds = %v, want [9 2 1] (by name)", u.GroupIDs)
		}
	}

	// Refused, and nothing changes: an unknown group, a directory group, not a list.
	for _, body := range []any{[]int{1, 42}, []int{9}, "1", []string{"RH"}} {
		got := wantError(t, e.do(http.MethodPatch, userPath(alexID),
			map[string]any{"disabled": true, "groupIds": body}, withCookie(admin)),
			http.StatusUnprocessableEntity, "validation")
		if got.Fields["groupIds"] != "invalid" {
			t.Errorf("%v: fields = %v, want groupIds invalid", body, got.Fields)
		}
	}
	if e.count("SELECT count(*) FROM users WHERE id = ? AND disabled = 1", alexID) != 0 {
		t.Error("the account was disabled by a refused PATCH")
	}
	if e.count("SELECT count(*) FROM group_members WHERE user_id = ?", alexID) != 3 {
		t.Error("a refused PATCH changed the groups")
	}

	// null is "not sent"; [] leaves every local group.
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"groupIds": nil}, withCookie(admin)), http.StatusOK)
	if e.count("SELECT count(*) FROM group_members WHERE user_id = ?", alexID) != 3 {
		t.Error("null changed the groups")
	}
	wantStatus(t, e.do(http.MethodPatch, userPath(alexID), map[string]any{"groupIds": []int{}}, withCookie(admin)), http.StatusOK)
	if e.count("SELECT count(*) FROM group_members WHERE user_id = ?", alexID) != 1 {
		t.Error("[] did not leave the local groups (or left the directory one)")
	}
}
