package api

import (
	"net/http"
	"testing"
)

// The file routes read every entry of a node: a group's entry counts for its
// members, and two entries on one node (a group's and the user's own) both
// count, in whichever order the store hands them back.
func TestFileRoutesReadEveryEntryOfANode(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO groups (id, name) VALUES (1, 'Staff')`)
	f.exec(`INSERT INTO group_members (group_id, user_id) VALUES (1, ?)`, f.alex.ID)

	// "byGroup": the group alone, on a hidden folder that cuts inheritance.
	f.addNode("byGroup", 200, "", "By group", true)
	f.addFile("g1", 200, "byGroup", "g1.txt", "g")
	f.exec(`UPDATE nodes SET hidden_without_access = 1, inherit_acl = 0 WHERE id = 'byGroup'`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'byGroup', 'group', 1, 'read')`)

	// "groupFirst" and "userFirst": read for the group and write for alex,
	// written in both orders.
	f.addNode("groupFirst", 200, "", "Group first", true)
	f.addFile("a1", 200, "groupFirst", "a1.txt", "a")
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'groupFirst', 'group', 1, 'read')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'groupFirst', 'user', ?, 'write')`, f.alex.ID)
	f.addNode("userFirst", 200, "", "User first", true)
	f.addFile("b1", 200, "userFirst", "b1.txt", "b")
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'userFirst', 'user', ?, 'write')`, f.alex.ID)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'userFirst', 'group', 1, 'read')`)
	// A hidden folder with no entry for alex: nothing below it is his.
	f.addNode("closed", 200, "byGroup", "Closed", true)
	f.addFile("c1", 200, "closed", "c1.txt", "c")
	f.exec(`UPDATE nodes SET hidden_without_access = 1, inherit_acl = 0 WHERE id = 'closed'`)

	// The group's read: listed, read, downloaded; the hidden folder below
	// it without an entry stays out of the list and unknown by id.
	rec := f.do(http.MethodGet, "/api/v1/nodes/byGroup/children", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	if got := decodeAs[childrenResponse](t, rec); names(got.Children) != "g1.txt" || got.Access != "read" {
		t.Fatalf("By group for alex = %+v; want g1.txt alone, read", got)
	}
	wantStatus(t, f.do(http.MethodGet, "/api/v1/nodes/g1/download", nil, withCookie(f.alexC)), http.StatusOK)
	wantError(t, f.do(http.MethodPatch, "/api/v1/nodes/g1", map[string]any{"name": "x.txt"}, withCookie(f.alexC)), http.StatusForbidden, "forbidden")
	for _, path := range []string{"/api/v1/nodes/closed", "/api/v1/nodes/closed/children", "/api/v1/nodes/c1/download"} {
		wantError(t, f.do(http.MethodGet, path, nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	}

	// Both entries count: write wins over read, whatever their order.
	for _, c := range []struct{ folder, file string }{{"groupFirst", "a1"}, {"userFirst", "b1"}} {
		rec := f.do(http.MethodGet, "/api/v1/nodes/"+c.folder+"/children", nil, withCookie(f.alexC))
		wantStatus(t, rec, http.StatusOK)
		if got := decodeAs[childrenResponse](t, rec); got.Access != "write" {
			t.Errorf("%s: access = %q, want write", c.folder, got.Access)
		}
		wantStatus(t, f.do(http.MethodPatch, "/api/v1/nodes/"+c.file, map[string]any{"name": c.file + "-renamed.txt"}, withCookie(f.alexC)), http.StatusOK)
	}
}
