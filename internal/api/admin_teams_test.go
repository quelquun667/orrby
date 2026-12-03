package api

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

// The routes of #272: Administration > Groups and > Team spaces (types.ts,
// "Teams: groups" and "Teams: team spaces").

const (
	groupsPath = "/api/v1/admin/groups"
	tspacePath = "/api/v1/admin/spaces"
)

func idPath(base string, id int64) string { return base + "/" + strconv.FormatInt(id, 10) }

func TestAdminTeamRoutesAreForAdmins(t *testing.T) {
	f := newFilesTest(t)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, groupsPath}, {http.MethodPost, groupsPath}, {http.MethodGet, groupsPath + "/1"},
		{http.MethodPatch, groupsPath + "/1"}, {http.MethodDelete, groupsPath + "/1"},
		{http.MethodGet, tspacePath}, {http.MethodPost, tspacePath}, {http.MethodPatch, tspacePath + "/1"},
		{http.MethodDelete, tspacePath + "/1"}, {http.MethodPost, tspacePath + "/1/restore"},
	} {
		wantError(t, f.do(c.method, c.path, map[string]any{"name": "X"}), http.StatusUnauthorized, "unauthenticated")
		wantError(t, f.do(c.method, c.path, map[string]any{"name": "X"}, withCookie(f.alexC)), http.StatusForbidden, "forbidden")
	}
	if f.count("SELECT count(*) FROM groups") != 0 {
		t.Error("a refused request made a group")
	}
}

func TestAdminGroups(t *testing.T) {
	f := newFilesTest(t)
	admin := withCookie(f.adminC)

	// Created with its members and its "Create links".
	rec := f.do(http.MethodPost, groupsPath, map[string]any{
		"name": "  RH  ", "memberIds": []int64{f.alex.ID}, "linkPermission": "forbidden",
	}, admin)
	wantStatus(t, rec, http.StatusCreated)
	g := decodeJSONBody[groupDetailJSON](t, rec)
	if g.Name != "RH" || g.Source != "local" || g.MemberCount != 1 || len(g.Members) != 1 ||
		g.Members[0].Username != "alex" || g.LinkPermission != "forbidden" || g.Quota.Bytes != nil {
		t.Fatalf("created = %+v", g)
	}

	// Field rules, in the order of the contract; nothing is created.
	for _, c := range []struct {
		body        map[string]any
		field, code string
	}{
		{map[string]any{}, "name", "required"},
		{map[string]any{"name": " "}, "name", "required"},
		{map[string]any{"name": strings.Repeat("x", 65)}, "name", "too_long"},
		{map[string]any{"name": "a\tb"}, "name", "invalid"},
		{map[string]any{"name": "rh"}, "name", "taken"},
		{map[string]any{"name": "IT", "memberIds": []int64{f.alex.ID, 999}}, "memberIds", "invalid"},
		{map[string]any{"name": "IT", "linkPermission": "maybe"}, "linkPermission", "invalid"},
		{map[string]any{"name": "IT", "quota": map[string]any{"bytes": -1}}, "quota.bytes", "invalid"},
	} {
		got := wantError(t, f.do(http.MethodPost, groupsPath, c.body, admin), http.StatusUnprocessableEntity, "validation")
		if got.Fields[c.field] != c.code {
			t.Errorf("%v: fields = %v, want %s %s", c.body, got.Fields, c.field, c.code)
		}
	}
	if f.count("SELECT count(*) FROM groups") != 1 {
		t.Error("a refused POST made a group")
	}

	// Listed, and its detail tells where it has access.
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Compta', 'managed')`)
	f.addNode("bills", 200, "", "Factures", true)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES
		(200, NULL, 'group', ?, 'read'), (200, 'bills', 'group', ?, 'write')`, g.ID, g.ID)
	rec = f.do(http.MethodGet, groupsPath, nil, admin)
	wantStatus(t, rec, http.StatusOK)
	list := decodeJSONBody[struct{ Groups []groupJSON }](t, rec).Groups
	if len(list) != 1 || list[0].MemberCount != 1 || list[0].Name != "RH" {
		t.Fatalf("groups = %+v", list)
	}
	rec = f.do(http.MethodGet, idPath(groupsPath, g.ID), nil, admin)
	wantStatus(t, rec, http.StatusOK)
	g = decodeJSONBody[groupDetailJSON](t, rec)
	if len(g.Access) != 2 || g.Access[0].NodeID != nil || g.Access[0].Level != "read" ||
		g.Access[1].Path != "Factures" || g.Access[1].Level != "write" || g.Access[1].SpaceName != "Compta" {
		t.Errorf("access = %+v", g.Access)
	}
	wantError(t, f.do(http.MethodGet, groupsPath+"/999", nil, admin), http.StatusNotFound, "not_found")
	wantError(t, f.do(http.MethodGet, groupsPath+"/abc", nil, admin), http.StatusNotFound, "not_found")

	// Renamed (its own name in another case is free), members as a whole list.
	rec = f.do(http.MethodPatch, idPath(groupsPath, g.ID), map[string]any{
		"name": "rh", "memberIds": []int64{f.admin.ID}, "linkPermission": "default",
	}, admin)
	wantStatus(t, rec, http.StatusOK)
	g = decodeJSONBody[groupDetailJSON](t, rec)
	if g.Name != "rh" || len(g.Members) != 1 || g.Members[0].ID != f.admin.ID || g.LinkPermission != "default" {
		t.Errorf("updated = %+v", g)
	}
	if f.count("SELECT count(*) FROM link_permissions WHERE principal_kind = 'group'") != 0 {
		t.Error("default kept a row of link_permissions")
	}
	wantError(t, f.do(http.MethodPatch, groupsPath+"/999", map[string]any{"name": "X"}, admin), http.StatusNotFound, "not_found")
	got := wantError(t, f.do(http.MethodPatch, idPath(groupsPath, g.ID), map[string]any{"memberIds": []int64{999}}, admin),
		http.StatusUnprocessableEntity, "validation")
	if got.Fields["memberIds"] != "invalid" || f.count("SELECT count(*) FROM group_members") != 1 {
		t.Errorf("an unknown member: %v, members changed", got.Fields)
	}

	// A directory group keeps its name and members, from there.
	f.exec(`INSERT INTO groups (id, name, source, external_id) VALUES (50, 'AD', 'ldap', 'cn=ad')`)
	wantError(t, f.do(http.MethodPatch, groupsPath+"/50", map[string]any{"name": "Other"}, admin), http.StatusConflict, "group_from_directory")
	wantError(t, f.do(http.MethodPatch, groupsPath+"/50", map[string]any{"memberIds": []int64{}}, admin), http.StatusConflict, "group_from_directory")
	wantStatus(t, f.do(http.MethodPatch, groupsPath+"/50", map[string]any{"linkPermission": "allowed"}, admin), http.StatusOK)

	// Deleted with its members, entries and "Create links".
	wantStatus(t, f.do(http.MethodPatch, idPath(groupsPath, g.ID), map[string]any{"linkPermission": "allowed"}, admin), http.StatusOK)
	wantStatus(t, f.do(http.MethodDelete, idPath(groupsPath, g.ID), nil, admin), http.StatusNoContent)
	for _, q := range []string{
		"SELECT count(*) FROM group_members WHERE group_id = ?",
		"SELECT count(*) FROM acl_entries WHERE principal_type = 'group' AND principal_id = ?",
		"SELECT count(*) FROM link_permissions WHERE principal_kind = 'group' AND principal_id = ?",
	} {
		if f.count(q, g.ID) != 0 {
			t.Errorf("%s: left after the delete", q)
		}
	}
	wantError(t, f.do(http.MethodDelete, idPath(groupsPath, g.ID), nil, admin), http.StatusNotFound, "not_found")
}

// teamSpaceIn creates a team space through the API and returns it.
func (f *filesTest) teamSpaceIn(name string, access ...map[string]any) teamSpaceJSON {
	f.t.Helper()
	if access == nil {
		access = []map[string]any{}
	}
	rec := f.do(http.MethodPost, tspacePath, map[string]any{"name": name, "access": access}, withCookie(f.adminC))
	wantStatus(f.t, rec, http.StatusCreated)
	return decodeJSONBody[teamSpaceJSON](f.t, rec)
}

func userEntry(id int64, level string) map[string]any {
	return map[string]any{"principal": map[string]any{"kind": "user", "id": id}, "level": level}
}

func groupEntry(id int64, level string) map[string]any {
	return map[string]any{"principal": map[string]any{"kind": "group", "id": id}, "level": level}
}

func (f *filesTest) sidebarHas(c *http.Cookie, id int64) bool {
	f.t.Helper()
	rec := f.do(http.MethodGet, "/api/v1/spaces", nil, withCookie(c))
	wantStatus(f.t, rec, http.StatusOK)
	return strings.Contains(rec.Body.String(), `"id":`+strconv.FormatInt(id, 10)+`,`)
}

func TestAdminTeamSpacesCreateAndChange(t *testing.T) {
	f := newFilesTest(t)
	admin := withCookie(f.adminC)
	bobID := f.createUser(f.adminC, "bob", false)
	f.exec(`INSERT INTO groups (id, name) VALUES (7, 'Comptables')`)
	f.exec(`INSERT INTO group_members (group_id, user_id) VALUES (7, ?)`, bobID)

	sp := f.teamSpaceIn(" Compta ", userEntry(f.alex.ID, "write"), groupEntry(7, "read"))
	if sp.Name != "Compta" || len(sp.Access) != 2 || sp.DeletedAt != nil || sp.PurgeAt != nil ||
		sp.Quota.Unlimited || sp.EffectiveQuota.Source != "none" || sp.EffectiveQuota.State != "ok" {
		t.Fatalf("created = %+v", sp)
	}
	names := map[string]string{}
	for _, e := range sp.Access {
		names[e.Principal.Kind+e.Principal.Name] = e.Level
	}
	if names["useralex"] != "write" || names["groupComptables"] != "read" {
		t.Errorf("access = %+v", sp.Access)
	}
	if f.count("SELECT count(*) FROM spaces WHERE id = ? AND type = 'managed' AND owner_id IS NULL", sp.ID) != 1 {
		t.Error("not a managed space without an owner")
	}

	// The people with access see it in the sidebar; nobody else does.
	bobC := sessionCookieOf(t, f.login("bob", userPassword, false))
	if !f.sidebarHas(f.alexC, sp.ID) || !f.sidebarHas(bobC, sp.ID) {
		t.Error("alex (entry) or bob (group) does not see the space")
	}
	f.createUser(f.adminC, "carol", false)
	carolC := sessionCookieOf(t, f.login("carol", userPassword, false))
	if f.sidebarHas(carolC, sp.ID) {
		t.Error("carol, without access, sees the space")
	}

	// Field rules; nothing is made.
	for _, c := range []struct {
		body        map[string]any
		field, code string
	}{
		{map[string]any{"access": []any{}}, "name", "required"},
		{map[string]any{"name": "a/b"}, "name", "invalid"},
		{map[string]any{"name": strings.Repeat("é", 65)}, "name", "too_long"},
		{map[string]any{"name": "COMPTA"}, "name", "taken"},
		{map[string]any{"name": "RH", "access": []any{userEntry(999, "read")}}, "access", "invalid"},
		{map[string]any{"name": "RH", "access": []any{groupEntry(999, "read")}}, "access", "invalid"},
		{map[string]any{"name": "RH", "access": []any{userEntry(f.alex.ID, "owner")}}, "access", "invalid"},
		{map[string]any{"name": "RH", "access": []any{userEntry(f.alex.ID, "read"), userEntry(f.alex.ID, "full")}}, "access", "invalid"},
		{map[string]any{"name": "RH", "quota": map[string]any{"unlimited": true}}, "quota.unlimited", "invalid"},
	} {
		got := wantError(t, f.do(http.MethodPost, tspacePath, c.body, admin), http.StatusUnprocessableEntity, "validation")
		if got.Fields[c.field] != c.code {
			t.Errorf("%v: fields = %v, want %s %s", c.body, got.Fields, c.field, c.code)
		}
	}
	if f.count("SELECT count(*) FROM spaces WHERE type = 'managed' AND owner_id IS NULL") != 1 {
		t.Error("a refused POST made a space")
	}

	// Renamed, and its access saved as a whole list.
	rec := f.do(http.MethodPatch, idPath(tspacePath, sp.ID), map[string]any{
		"name": "Comptabilité", "access": []any{userEntry(bobID, "full")},
	}, admin)
	wantStatus(t, rec, http.StatusOK)
	sp = decodeJSONBody[teamSpaceJSON](t, rec)
	if sp.Name != "Comptabilité" || len(sp.Access) != 1 || sp.Access[0].Principal.Name != "bob" || sp.Access[0].Level != "full" {
		t.Errorf("updated = %+v", sp)
	}
	if f.sidebarHas(f.alexC, sp.ID) {
		t.Error("alex, taken out of the list, still sees the space")
	}
	got := wantError(t, f.do(http.MethodPatch, idPath(tspacePath, sp.ID), map[string]any{"access": []any{userEntry(999, "read")}}, admin),
		http.StatusUnprocessableEntity, "validation")
	if got.Fields["access"] != "invalid" || f.count("SELECT count(*) FROM acl_entries WHERE space_id = ?", sp.ID) != 1 {
		t.Error("a refused access list changed the entries")
	}

	// Only team spaces: a personal or a mounted one is not found.
	for _, id := range []int64{f.alexSpace, f.mountedSpace, 999} {
		wantError(t, f.do(http.MethodPatch, idPath(tspacePath, id), map[string]any{"name": "X"}, admin), http.StatusNotFound, "not_found")
		wantError(t, f.do(http.MethodDelete, idPath(tspacePath, id), map[string]any{"confirmName": "X"}, admin), http.StatusNotFound, "not_found")
	}
	rec = f.do(http.MethodGet, tspacePath, nil, admin)
	wantStatus(t, rec, http.StatusOK)
	if all := decodeJSONBody[struct{ Spaces []teamSpaceJSON }](t, rec).Spaces; len(all) != 1 || all[0].ID != sp.ID {
		t.Errorf("listed = %+v, want the team space only", all)
	}
}

func TestAdminTeamSpaceSoftDelete(t *testing.T) {
	f := newFilesTest(t)
	admin := withCookie(f.adminC)
	sp := f.teamSpaceIn("RH", userEntry(f.alex.ID, "full"))
	f.addNode("payroll", sp.ID, "", "Paie", true)
	key := f.addFile("slip", sp.ID, "payroll", "bulletin-alex.pdf", "payslip")
	f.exec(`UPDATE nodes SET updated_at = ? WHERE space_id = ?`, f.clock.Unix(), sp.ID)
	wantStatus(t, f.do(http.MethodPut, "/api/v1/favorites/slip", nil, withCookie(f.alexC)), http.StatusNoContent)

	// Everything alex reads, before the delete.
	reads := []string{
		"/api/v1/spaces", "/api/v1/favorites", "/api/v1/recent", "/api/v1/search?q=bulletin",
	}
	for _, p := range reads {
		rec := f.do(http.MethodGet, p, nil, withCookie(f.alexC))
		wantStatus(t, rec, http.StatusOK)
		if !strings.Contains(rec.Body.String(), "bulletin-alex.pdf") && !strings.Contains(rec.Body.String(), `"RH"`) {
			t.Fatalf("%s before the delete: %s", p, rec.Body.String())
		}
	}
	wantStatus(t, f.do(http.MethodGet, "/api/v1/nodes/slip", nil, withCookie(f.alexC)), http.StatusOK)

	// The name typed again, whatever the case.
	wantError(t, f.do(http.MethodDelete, idPath(tspacePath, sp.ID), map[string]any{"confirmName": "R"}, admin), http.StatusConflict, "space_confirm_mismatch")
	wantError(t, f.do(http.MethodDelete, idPath(tspacePath, sp.ID), map[string]any{}, admin), http.StatusConflict, "space_confirm_mismatch")
	wantStatus(t, f.do(http.MethodDelete, idPath(tspacePath, sp.ID), map[string]any{"confirmName": " rh "}, admin), http.StatusNoContent)

	// Gone from everywhere, for alex and for the admin.
	for _, c := range []*http.Cookie{f.alexC, f.adminC} {
		for _, p := range reads {
			rec := f.do(http.MethodGet, p, nil, withCookie(c))
			wantStatus(t, rec, http.StatusOK)
			if strings.Contains(rec.Body.String(), "bulletin-alex.pdf") || strings.Contains(rec.Body.String(), `"RH"`) {
				t.Errorf("%s after the delete still shows it: %s", p, rec.Body.String())
			}
		}
		for _, p := range []string{"/api/v1/nodes/slip", "/api/v1/nodes/payroll/children", idPath("/api/v1/spaces", sp.ID) + "/children"} {
			wantError(t, f.do(http.MethodGet, p, nil, withCookie(c)), http.StatusNotFound, "not_found")
		}
	}
	// Nothing else moved: files, entries, blob.
	if f.count("SELECT count(*) FROM nodes WHERE space_id = ? AND deleted_at IS NULL", sp.ID) != 2 ||
		f.count("SELECT count(*) FROM acl_entries WHERE space_id = ?", sp.ID) != 1 || f.blobGone(key) {
		t.Error("the soft delete touched the files, the entries or the blob")
	}
	// Changing it, deleting it again: not found.
	wantError(t, f.do(http.MethodPatch, idPath(tspacePath, sp.ID), map[string]any{"name": "X"}, admin), http.StatusNotFound, "not_found")
	wantError(t, f.do(http.MethodDelete, idPath(tspacePath, sp.ID), map[string]any{"confirmName": "RH"}, admin), http.StatusNotFound, "not_found")

	// Administration lists it with its dates; its name is free again.
	rec := f.do(http.MethodGet, tspacePath, nil, admin)
	all := decodeJSONBody[struct{ Spaces []teamSpaceJSON }](t, rec).Spaces
	if len(all) != 1 || all[0].DeletedAt == nil || all[0].PurgeAt == nil ||
		*all[0].PurgeAt != isoTime(f.clock.Add(30*24*time.Hour).Unix()) {
		t.Fatalf("listed = %+v", all)
	}
	other := f.teamSpaceIn("rh")

	// Restored only once the new one is renamed, as it was.
	wantError(t, f.do(http.MethodPost, idPath(tspacePath, sp.ID)+"/restore", nil, admin), http.StatusConflict, "space_name_taken")
	wantStatus(t, f.do(http.MethodPatch, idPath(tspacePath, other.ID), map[string]any{"name": "RH 2"}, admin), http.StatusOK)
	rec = f.do(http.MethodPost, idPath(tspacePath, sp.ID)+"/restore", nil, admin)
	wantStatus(t, rec, http.StatusOK)
	if back := decodeJSONBody[teamSpaceJSON](t, rec); back.DeletedAt != nil || len(back.Access) != 1 {
		t.Errorf("restored = %+v", back)
	}
	wantStatus(t, f.do(http.MethodGet, "/api/v1/nodes/slip", nil, withCookie(f.alexC)), http.StatusOK)
	// A space in use is not restored.
	wantError(t, f.do(http.MethodPost, idPath(tspacePath, sp.ID)+"/restore", nil, admin), http.StatusNotFound, "not_found")
}

func TestAdminTeamSpacePurge(t *testing.T) {
	f := newFilesTest(t)
	admin := withCookie(f.adminC)
	sp := f.teamSpaceIn("Compta", userEntry(f.alex.ID, "full"))
	keep := f.teamSpaceIn("RH")
	key := f.addFile("bill", sp.ID, "", "facture.pdf", "bill")
	kept := f.addFile("memo", keep.ID, "", "memo.txt", "memo")
	f.exec(`INSERT INTO file_type_rules (scope, space_id, kind, pattern, effect, created_at) VALUES ('space', ?, 'extension', 'exe', 'deny', 1)`, sp.ID)
	wantStatus(t, f.do(http.MethodDelete, idPath(tspacePath, sp.ID), map[string]any{"confirmName": "Compta"}, admin), http.StatusNoContent)

	// Within 30 days: the hourly purge leaves it.
	f.clock = f.clock.Add(30*24*time.Hour - time.Second)
	settle(f.srv)
	f.srv.PurgeTrash(t.Context(), 30*24*time.Hour)
	if f.count("SELECT count(*) FROM spaces WHERE id = ?", sp.ID) != 1 || f.blobGone(key) {
		t.Fatal("purged before its 30 days")
	}

	// After: purged, files, blob, entries and rules; nothing of the other space.
	f.clock = f.clock.Add(time.Second)
	admin = withCookie(sessionCookieOf(t, f.login("admin", adminPassword, false)))
	wantError(t, f.do(http.MethodPost, idPath(tspacePath, sp.ID)+"/restore", nil, admin), http.StatusNotFound, "not_found")
	settle(f.srv)
	f.srv.PurgeTrash(t.Context(), 30*24*time.Hour)
	for _, q := range []string{
		"SELECT count(*) FROM spaces WHERE id = ?", "SELECT count(*) FROM nodes WHERE space_id = ?",
		"SELECT count(*) FROM acl_entries WHERE space_id = ?", "SELECT count(*) FROM file_type_rules WHERE space_id = ?",
	} {
		if f.count(q, sp.ID) != 0 {
			t.Errorf("%s: left after the purge", q)
		}
	}
	if !f.blobGone(key) || f.blobGone(kept) || f.count("SELECT count(*) FROM spaces WHERE id = ?", keep.ID) != 1 {
		t.Error("the purge missed the blob or touched the other space")
	}
}

// The purge leaves no row naming the space or one of its nodes, in any
// table, but the "delete" changes of the feed (#272, owner's decision,
// 2026-11-25).
func TestAdminTeamSpacePurgeLeavesNoRow(t *testing.T) {
	f := newFilesTest(t)
	admin := withCookie(f.adminC)
	sp := f.teamSpaceIn("Compta", userEntry(f.alex.ID, "full"))
	keep := f.teamSpaceIn("RH")
	f.exec(`INSERT OR REPLACE INTO history_spaces (space_id, recording, floor_at) VALUES (?, 1, 0)`, sp.ID)
	key := f.addFile("bill", sp.ID, "", "facture.pdf", "bill")
	kept := f.addFile("memo", keep.ID, "", "memo.txt", "memo")
	f.exec(`UPDATE nodes SET object_key = 'newkey-bill', size = 5 WHERE id = 'bill'`)
	f.exec(`INSERT INTO thumbnails (node_id, size, object_key) VALUES ('bill', 256, 'thumb-bill')`)
	wantStatus(t, f.do(http.MethodPut, "/api/v1/favorites/bill", nil, withCookie(f.alexC)), http.StatusNoContent)
	f.exec(`INSERT INTO share_links (kind, token_hash, node_id, created_by, created_at) VALUES ('share', randomblob(32), 'bill', ?, 1)`, f.alex.ID)
	f.exec(`INSERT INTO share_links (kind, token_hash, node_id, created_by, created_at) VALUES ('share', randomblob(32), 'memo', ?, 1)`, f.alex.ID)
	f.exec(`INSERT INTO tasks (owner_id, kind, input_node_id, created_at, updated_at) VALUES (?, 'convert', 'bill', 1, 1)`, f.alex.ID)
	f.exec(`INSERT INTO addon_blob_saves (addon_id, key, owner_id, node_id) VALUES ('notes', 'k1', ?, 'bill')`, f.alex.ID)

	wantStatus(t, f.do(http.MethodDelete, idPath(tspacePath, sp.ID), map[string]any{"confirmName": "Compta"}, admin), http.StatusNoContent)
	f.clock = f.clock.Add(30 * 24 * time.Hour)
	settle(f.srv)
	f.srv.PurgeTrash(t.Context(), 30*24*time.Hour)
	if f.count("SELECT count(*) FROM spaces WHERE id = ?", sp.ID) != 0 {
		t.Fatal("not purged")
	}
	rows, err := f.db.QueryContext(t.Context(), `SELECT m.name, p.name FROM sqlite_master m, pragma_table_info(m.name) p
		WHERE m.type = 'table' AND (p.name = 'space_id' OR p.name LIKE '%node_id')`)
	if err != nil {
		t.Fatal(err)
	}
	var cols [][2]string
	for rows.Next() {
		var c [2]string
		if err := rows.Scan(&c[0], &c[1]); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, c)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if len(cols) < 10 {
		t.Fatalf("only %d columns found", len(cols))
	}
	for _, c := range cols {
		// The audit log keeps its history (180 days by default): its lines
		// are never changed and it has no foreign key on purpose. A space id
		// is never given again (spaces is AUTOINCREMENT since 00013), so the
		// id it keeps names nothing else (#277, owner's decision, 2026-11-25).
		if c[0] == "audit_log" {
			continue
		}
		q := "SELECT count(*) FROM " + c[0] + " WHERE " + c[1] + " = ?"
		arg := any(sp.ID)
		if c[1] != "space_id" {
			arg = "bill"
		}
		if c[0] == "node_changes" {
			q += " AND kind <> 'delete'"
		}
		if n := f.count(q, arg); n != 0 {
			t.Errorf("left after the purge: %s.%s = %d row(s)", c[0], c[1], n)
		}
	}
	if !f.blobGone(key) || f.blobGone(kept) || f.count("SELECT count(*) FROM share_links WHERE node_id = 'memo'") != 1 {
		t.Error("the purge missed the blob or touched the other space")
	}
}

// The "space.purge" line of the audit log outlives the space: it keeps the
// space's id and name once nothing else names them (#277).
func TestTeamSpacePurgeAuditKeepsTheName(t *testing.T) {
	f := newFilesTest(t)
	sp := f.teamSpaceIn("Compta")
	f.addFile("bill", sp.ID, "", "facture.pdf", "bill")
	wantStatus(t, f.do(http.MethodDelete, idPath(tspacePath, sp.ID), map[string]any{"confirmName": "Compta"}, withCookie(f.adminC)), http.StatusNoContent)
	f.clock = f.clock.Add(31 * 24 * time.Hour)
	settle(f.srv)
	f.srv.PurgeTrash(t.Context(), 30*24*time.Hour)
	if f.count("SELECT count(*) FROM spaces WHERE id = ?", sp.ID) != 0 {
		t.Fatal("not purged")
	}
	var spaceName, label, kind, target string
	if err := f.db.QueryRowContext(t.Context(), `SELECT space_name, target_label, target_kind, target_id
		FROM audit_log WHERE action = 'space.purge' AND space_id = ?`, sp.ID).Scan(&spaceName, &label, &kind, &target); err != nil {
		t.Fatalf("no space.purge line: %v", err)
	}
	if spaceName != "Compta" || label != "Compta" || kind != "space" || target != strconv.FormatInt(sp.ID, 10) {
		t.Errorf("space.purge line = %q %q %q %q, want the space's name and id", spaceName, label, kind, target)
	}
}

// Each chunk of the purge reads the space again: one restored meanwhile
// (the clock went back) loses nothing (#272).
func TestTeamSpaceShrinkStopsOnceRestored(t *testing.T) {
	f := newFilesTest(t)
	f.srv.chunkOverride = 1
	sp := f.teamSpaceIn("Compta")
	for _, id := range []string{"a", "b", "c"} {
		f.addFile(id, sp.ID, "", id+".txt", id)
	}
	wantStatus(t, f.do(http.MethodDelete, idPath(tspacePath, sp.ID), map[string]any{"confirmName": "Compta"}, withCookie(f.adminC)), http.StatusNoContent)
	f.clock = f.clock.Add(31 * 24 * time.Hour)
	f.exec(`UPDATE spaces SET deleted_at = NULL WHERE id = ?`, sp.ID)
	if _, err := f.srv.shrinkSpaceWhile(t.Context(), sp.ID, f.srv.teamSpacePurgeable); err != nil {
		t.Fatal(err)
	}
	if n := f.count("SELECT count(*) FROM nodes WHERE space_id = ?", sp.ID); n != 3 {
		t.Errorf("a restored space lost files: %d left", n)
	}
	// Deleted again and past its days: the chunks do their work.
	f.exec(`UPDATE spaces SET deleted_at = 1 WHERE id = ?`, sp.ID)
	if _, err := f.srv.shrinkSpaceWhile(t.Context(), sp.ID, f.srv.teamSpacePurgeable); err != nil {
		t.Fatal(err)
	}
	if n := f.count("SELECT count(*) FROM nodes WHERE space_id = ?", sp.ID); n > 1 {
		t.Errorf("the chunks left %d nodes", n)
	}
}

// The trash of a deleted team space waits during its 30 days: restored, the
// space comes back with it (#272).
func TestDeletedTeamSpaceTrashWaits(t *testing.T) {
	f := newFilesTest(t)
	sp := f.teamSpaceIn("Compta")
	f.addFile("old", sp.ID, "", "old.txt", "old")
	f.exec(`UPDATE nodes SET deleted_at = ? WHERE id = 'old'`, f.clock.Unix())
	f.clock = f.clock.Add(24 * time.Hour)
	admin := withCookie(sessionCookieOf(t, f.login("admin", adminPassword, false)))
	wantStatus(t, f.do(http.MethodDelete, idPath(tspacePath, sp.ID), map[string]any{"confirmName": "Compta"}, admin), http.StatusNoContent)
	f.clock = f.clock.Add(28 * 24 * time.Hour)
	settle(f.srv)
	f.srv.PurgeTrash(t.Context(), 24*time.Hour)
	if f.count("SELECT count(*) FROM nodes WHERE id = 'old'") != 1 {
		t.Fatal("the trash of a deleted team space expired")
	}
	admin = withCookie(sessionCookieOf(t, f.login("admin", adminPassword, false)))
	wantStatus(t, f.do(http.MethodPost, idPath(tspacePath, sp.ID)+"/restore", nil, admin), http.StatusOK)
	if f.count("SELECT count(*) FROM nodes WHERE id = 'old' AND deleted_at IS NOT NULL") != 1 {
		t.Error("the restored space lost its trash")
	}
	// Restored, its trash expires again.
	settle(f.srv)
	f.srv.PurgeTrash(t.Context(), 24*time.Hour)
	if f.count("SELECT count(*) FROM nodes WHERE id = 'old'") != 0 {
		t.Error("the trash of a restored space no longer expires")
	}
}

// The query of the trash purge leaves out the trash of a deleted team space
// by itself (the guards of the purge in Go would hide its loss, as they judge
// the space too), and lists it again once the space is restored (#272).
func TestListPurgeableTrashSkipsDeletedTeamSpace(t *testing.T) {
	f := newFilesTest(t)
	sp := f.teamSpaceIn("Compta")
	f.addFile("old", sp.ID, "", "old.txt", "old")
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'old'`)
	before := sql.NullInt64{Int64: f.clock.Unix(), Valid: true}
	list := func() int {
		ids, err := f.srv.q.ListPurgeableTrash(t.Context(), before)
		if err != nil {
			t.Fatal(err)
		}
		return len(ids)
	}
	if list() != 1 {
		t.Fatal("the trash of a live team space is not listed")
	}
	f.exec(`UPDATE spaces SET deleted_at = 1 WHERE id = ?`, sp.ID)
	if n := list(); n != 0 {
		t.Errorf("the trash of a deleted team space is listed: %d item(s)", n)
	}
	f.exec(`UPDATE spaces SET deleted_at = NULL WHERE id = ?`, sp.ID)
	if list() != 1 {
		t.Error("the trash of a restored team space is not listed")
	}
}

// A big folder in the trash of a deleted team space, past the trash delay but
// within the 30 days of the space: the purge, chunks included, deletes
// nothing, and a restore gives it all back (#272).
func TestDeletedTeamSpaceBigTrashStays(t *testing.T) {
	f := newFilesTest(t)
	f.srv.chunkOverride = 2
	sp := f.teamSpaceIn("Compta")
	f.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size) VALUES ('dir', ?, NULL, 'dir', 1, 0)`, sp.ID)
	keys := map[string]string{}
	for _, id := range []string{"a", "b", "c", "d", "e", "g"} {
		keys[id] = f.addFile(id, sp.ID, "dir", id+".txt", id)
	}
	f.exec(`UPDATE nodes SET deleted_at = ?, trash_batch = 'b1' WHERE space_id = ?`, f.clock.Unix(), sp.ID)
	f.clock = f.clock.Add(24 * time.Hour)
	admin := withCookie(sessionCookieOf(t, f.login("admin", adminPassword, false)))
	wantStatus(t, f.do(http.MethodDelete, idPath(tspacePath, sp.ID), map[string]any{"confirmName": "Compta"}, admin), http.StatusNoContent)
	f.clock = f.clock.Add(10 * 24 * time.Hour)
	settle(f.srv)
	f.srv.PurgeTrash(t.Context(), 24*time.Hour)
	if n := f.count("SELECT count(*) FROM nodes WHERE space_id = ?", sp.ID); n != 7 {
		t.Fatalf("the purge touched the trash of a deleted team space: %d of 7 nodes left", n)
	}
	for id, k := range keys {
		if f.blobGone(k) {
			t.Errorf("the blob of %s is gone", id)
		}
	}
	admin = withCookie(sessionCookieOf(t, f.login("admin", adminPassword, false)))
	wantStatus(t, f.do(http.MethodPost, idPath(tspacePath, sp.ID)+"/restore", nil, admin), http.StatusOK)
	if n := f.count("SELECT count(*) FROM nodes WHERE space_id = ? AND deleted_at IS NOT NULL", sp.ID); n != 7 {
		t.Errorf("the restore did not give the trash back: %d of 7", n)
	}
	// Restored, the trash expires as any other.
	settle(f.srv)
	f.srv.PurgeTrash(t.Context(), 24*time.Hour)
	if n := f.count("SELECT count(*) FROM nodes WHERE space_id = ?", sp.ID); n != 0 {
		t.Errorf("the trash of a restored space did not expire: %d left", n)
	}
}

// The background jobs and the addons' feed skip a deleted team space, and
// take it again once restored (#272).
func TestDeletedTeamSpaceBackgroundWork(t *testing.T) {
	f := newFilesTest(t)
	sp := f.teamSpaceIn("Compta")
	f.addFile("clip", sp.ID, "", "clip.mp4", "clip")
	f.exec(`UPDATE nodes SET mime = 'video/mp4' WHERE id = 'clip'`)
	f.exec(`DELETE FROM hash_jobs`)
	f.exec(`DELETE FROM preview_jobs`)
	f.exec(`INSERT INTO hash_jobs (node_id, not_before) VALUES ('clip', 0)`)
	f.exec(`INSERT INTO preview_jobs (node_id) VALUES ('clip')`)
	wantStatus(t, f.do(http.MethodDelete, idPath(tspacePath, sp.ID), map[string]any{"confirmName": "Compta"}, withCookie(f.adminC)), http.StatusNoContent)

	reach := func() (feed, hash, prev bool) {
		files, err := f.srv.q.ListLiveFilesAfter(t.Context(), store.ListLiveFilesAfterParams{Prefix: "video/", After: "", Lim: 100})
		if err != nil {
			t.Fatal(err)
		}
		feed = len(files) == 1
		_, err = f.srv.q.ClaimHashJob(t.Context(), f.clock.Unix())
		hash = err == nil
		_, err = f.srv.q.ClaimPreviewJob(t.Context(), store.ClaimPreviewJobParams{Now: f.clock.Unix(), Latest: f.clock.Unix()})
		prev = err == nil
		return feed, hash, prev
	}
	if feed, hash, prev := reach(); feed || hash || prev {
		t.Errorf("deleted space: feed %v, hash job %v, preview job %v", feed, hash, prev)
	}
	if f.count("SELECT count(*) FROM hash_jobs") != 1 || f.count("SELECT count(*) FROM preview_jobs") != 1 {
		t.Error("the jobs of a deleted space went")
	}
	f.exec(`UPDATE spaces SET deleted_at = NULL WHERE id = ?`, sp.ID)
	if feed, hash, prev := reach(); !feed || !hash || !prev {
		t.Errorf("restored space: feed %v, hash job %v, preview job %v", feed, hash, prev)
	}
}

// A directory group is not deleted (#272, v0.7 syncs it).
func TestAdminDirectoryGroupStays(t *testing.T) {
	f := newFilesTest(t)
	admin := withCookie(f.adminC)
	f.exec(`INSERT INTO groups (id, name, source, external_id) VALUES (50, 'AD', 'ldap', 'cn=ad')`)
	wantError(t, f.do(http.MethodDelete, groupsPath+"/50", nil, admin), http.StatusConflict, "group_from_directory")
	if f.count("SELECT count(*) FROM groups WHERE id = 50") != 1 {
		t.Error("the directory group went")
	}
}

// A change of groups shows on the Home at once: its kept answers go (#272).
func TestAdminGroupChangeForgetsHome(t *testing.T) {
	f := newFilesTest(t)
	admin := withCookie(f.adminC)
	home := func() string {
		rec := f.do(http.MethodGet, "/api/v1/home", nil, withCookie(f.alexC))
		wantStatus(t, rec, http.StatusOK)
		return rec.Body.String()
	}
	rec := f.do(http.MethodPost, groupsPath, map[string]any{"name": "Compta", "memberIds": []int64{}}, admin)
	wantStatus(t, rec, http.StatusCreated)
	g := decodeJSONBody[groupDetailJSON](t, rec)
	f.teamSpaceIn("Ledger", groupEntry(g.ID, "read"))
	if strings.Contains(home(), "Ledger") {
		t.Fatal("alex sees the space before joining")
	}
	wantStatus(t, f.do(http.MethodPatch, idPath(groupsPath, g.ID), map[string]any{"memberIds": []int64{f.alex.ID}}, admin), http.StatusOK)
	if !strings.Contains(home(), "Ledger") {
		t.Error("joined: the Home kept the old answer")
	}
	wantStatus(t, f.do(http.MethodPatch, "/api/v1/admin/users/"+strconv.FormatInt(f.alex.ID, 10), map[string]any{"groupIds": []int64{}}, admin), http.StatusOK)
	if strings.Contains(home(), "Ledger") {
		t.Error("left by the Users page: the Home kept the old answer")
	}
	wantStatus(t, f.do(http.MethodPatch, idPath(groupsPath, g.ID), map[string]any{"memberIds": []int64{f.alex.ID}}, admin), http.StatusOK)
	home()
	wantStatus(t, f.do(http.MethodDelete, idPath(groupsPath, g.ID), nil, admin), http.StatusNoContent)
	if strings.Contains(home(), "Ledger") {
		t.Error("group deleted: the Home kept the old answer")
	}
}
