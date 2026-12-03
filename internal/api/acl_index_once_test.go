package api

import (
	"fmt"
	"net/http"
	"testing"
)

// The requests that judge every node of a folder or of a subtree build the
// access index of the space as many times for 50 nodes as for 1: built once
// per node, listing a folder of 1,000 subfolders in a space of 20,000
// access entries took minutes (#339).
//
// Not parallel: aclIndexBuilds counts the builds of the whole package. It
// allows a few builds of slack, for a computation another request may have
// left running; one build per node is 49 more.
func TestACLIndexBuiltOncePerRequest(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'full')`, f.alex.ID)
	f.addNode("to", 200, "", "Target", true)
	// "small" holds 1 folder and "large" 50, each folder with a file in it.
	for _, c := range []struct {
		id string
		n  int
	}{{"small", 1}, {"large", 50}} {
		f.addNode(c.id, 200, "", c.id, true)
		for i := range c.n {
			sub := fmt.Sprintf("%s%d", c.id, i)
			f.addNode(sub, 200, c.id, sub, true)
			f.addFile(sub+"f", 200, sub, "a.txt", "a")
			f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, ?, 'user', ?, 'full')`, sub, f.alex.ID)
		}
	}
	get := func(path string) func(id string) {
		return func(id string) {
			wantStatus(t, f.do(http.MethodGet, "/api/v1/nodes/"+id+path, nil, withCookie(f.alexC)), http.StatusOK)
		}
	}
	for _, c := range []struct {
		name string
		req  func(id string)
	}{
		{"list", get("/children")},
		{"list entries", get("/entries")},
		{"get the folder", get("")},
		{"favorites", func(id string) {
			f.star(id)
			if got := len(f.favorites()); got != 1 {
				t.Fatalf("%d favorites, want 1", got)
			}
			wantStatus(t, f.do(http.MethodDelete, "/api/v1/favorites/"+id, nil, withCookie(f.alexC)), http.StatusNoContent)
		}},
		{"public listing", func(id string) {
			l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": id})
			wantStatus(t, f.pub(http.MethodGet, l.token, "/children", nil), http.StatusOK)
		}},
		{"move", func(id string) {
			wantStatus(t, f.do(http.MethodPatch, "/api/v1/nodes/"+id, map[string]any{"parentId": "to"}, withCookie(f.alexC)), http.StatusOK)
		}},
		{"trash, then list the trash", func(id string) {
			wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/"+id, nil, withCookie(f.alexC)), http.StatusNoContent)
			wantStatus(t, f.do(http.MethodGet, "/api/v1/trash", nil, withCookie(f.alexC)), http.StatusOK)
		}},
		{"restore", func(id string) {
			wantStatus(t, f.do(http.MethodPost, "/api/v1/nodes/"+id+"/restore", nil, withCookie(f.alexC)), http.StatusOK)
		}},
	} {
		builds := func(id string) int64 {
			before := aclIndexBuilds.Load()
			c.req(id)
			return aclIndexBuilds.Load() - before
		}
		small, large := builds("small"), builds("large")
		t.Logf("%s: %d builds for a folder of 1 node, %d for 50", c.name, small, large)
		if large > small+3 {
			t.Errorf("%s: %d builds of the access index for a folder of 50 nodes, %d for 1: one per node", c.name, large, small)
		}
	}
}
