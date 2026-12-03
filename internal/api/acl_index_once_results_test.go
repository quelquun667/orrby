package api

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

// The trash listing judges each item with the access index of its space: a
// folder is listed when alex may change everything under it, and an entry on
// a node below it that cuts inheritance counts, for or against him (#339).
func TestTrashListingUsesTheSpaceACLIndex(t *testing.T) {
	f := newFilesTest(t)
	f.newTeamSpace()
	// Each folder holds a subfolder with a file. "plain" inherits write from
	// the root; below the others the subfolder cuts inheritance and carries
	// an entry (or none).
	cases := []struct{ id, level string }{{"plain", ""}, {"granted", "write"}, {"readonly", "read"}, {"cutonly", ""}}
	for _, c := range cases {
		f.addNode(c.id, 200, "", c.id, true)
		f.addNode(c.id+"-in", 200, c.id, c.id+"-in", true)
		f.addFile(c.id+"-f", 200, c.id+"-in", c.id+".txt", c.id)
		f.exec(`UPDATE nodes SET deleted_at = 5 WHERE id IN (?, ?, ?)`, c.id, c.id+"-in", c.id+"-f")
		if c.id != "plain" {
			f.cutInheritance(c.id + "-in")
		}
		if c.level != "" {
			f.grant(c.id+"-in", c.level)
		}
	}

	rec := f.do(http.MethodGet, "/api/v1/trash", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	got := strings.Split(names(itemNodes(decodeAs[trashBody](t, rec).Items)), ",")
	slices.Sort(got)
	if want := "granted,plain"; strings.Join(got, ",") != want {
		t.Errorf("alex's trash = %v; want %s (his write entry below a cut counts, read only or no entry does not)", got, want)
	}
}

// A public listing of a folder shows only what its creator may read, level
// worked out from the access entries of the space: a child below a cut that
// carries an entry for the creator is listed, one that refuses them or is
// hidden from them is not (#339).
func TestPublicListingUsesTheSpaceACLIndex(t *testing.T) {
	f := newFilesTest(t, withVault(t))
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.grant("", "full")
	f.addNode("docs", 200, "", "Docs", true)
	for _, c := range []struct{ id, name string }{{"plain", "Plain"}, {"granted", "Granted"}, {"refused", "Refused"}, {"hidden", "Hidden"}} {
		f.addNode(c.id, 200, "docs", c.name, true)
		f.addFile(c.id+"-f", 200, c.id, c.id+".txt", c.id)
	}
	// "granted" cuts inheritance and gives the creator an entry; "refused"
	// cuts it and gives nothing; "hidden" does the same and is hidden.
	f.cutInheritance("granted")
	f.grant("granted", "full")
	f.cutInheritance("refused")
	f.exec(`UPDATE nodes SET hidden_without_access = 1, inherit_acl = 0 WHERE id = 'hidden'`)

	l := f.newLink(f.alexC, map[string]any{"kind": "share", "nodeId": "docs"})
	rec := f.pub(http.MethodGet, l.token, "/children", nil)
	wantStatus(t, rec, http.StatusOK)
	var got []string
	for _, it := range decodeAs[struct {
		Items []struct{ Name string } `json:"items"`
	}](t, rec).Items {
		got = append(got, it.Name)
	}
	slices.Sort(got)
	if want := "Granted,Plain"; strings.Join(got, ",") != want {
		t.Errorf("public items = %v; want %s, not the folder that refuses the creator nor the hidden one", got, want)
	}
}
