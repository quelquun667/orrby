package api

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
)

type favoritesBody struct {
	Favorites []favoriteJSON `json:"favorites"`
}

func favoriteNames(fs []favoriteJSON) string {
	names := make([]string, len(fs))
	for i, f := range fs {
		names[i] = f.Name
	}
	return strings.Join(names, ",")
}

func (f *filesTest) favorites() []favoriteJSON {
	f.t.Helper()
	rec := f.do(http.MethodGet, "/api/v1/favorites", nil, withCookie(f.alexC))
	wantStatus(f.t, rec, http.StatusOK)
	return decodeAs[favoritesBody](f.t, rec).Favorites
}

func (f *filesTest) star(id string) {
	f.t.Helper()
	wantStatus(f.t, f.do(http.MethodPut, "/api/v1/favorites/"+id, nil, withCookie(f.alexC)), http.StatusNoContent)
}

// The routes need a session, and changes from another site are refused.
func TestFavoritesRoutesAuth(t *testing.T) {
	f := newFilesTest(t)
	f.addFile("a", f.alexSpace, "", "a.txt", "a")
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/favorites"},
		{http.MethodPut, "/api/v1/favorites/a"},
		{http.MethodDelete, "/api/v1/favorites/a"},
		{http.MethodGet, "/api/v1/recent"},
	} {
		wantError(t, f.do(c.method, c.path, nil), http.StatusUnauthorized, "unauthenticated")
		if c.method != http.MethodGet {
			wantError(t, f.do(c.method, c.path, nil, withCookie(f.alexC), withHeader("Origin", "https://evil.example")),
				http.StatusForbidden, "forbidden")
		}
	}
	if n := f.count(`SELECT count(*) FROM favorites`); n != 0 {
		t.Fatalf("%d favorites after refused calls", n)
	}
}

// Starring and unstarring answer 204 every time, need read on the node, and
// the star shows on listed nodes.
func TestFavoritesStarAndList(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("dir", f.alexSpace, "", "Docs", true)
	f.addFile("a", f.alexSpace, "dir", "a.txt", "a")
	f.addFile("b", f.alexSpace, "", "b.txt", "b")
	f.addFile("adm", f.adminSpace, "", "admin.txt", "x")
	f.newTeamSpace()
	f.addNode("box", 200, "", "Box", true)
	f.addFile("drp", 200, "box", "drop.txt", "d")
	f.cutInheritance("box")
	f.grant("box", "drop")

	f.star("a")
	f.star("a") // again: still 204, the first date kept
	f.star("dir")
	f.exec(`UPDATE favorites SET created_at = 10 WHERE node_id = 'a'`)
	f.exec(`UPDATE favorites SET created_at = 20 WHERE node_id = 'dir'`)
	// Nobody else's, a drop box's content, an unknown id: 404 like unknown.
	for _, id := range []string{"adm", "drp", "box", "nope"} {
		wantError(t, f.do(http.MethodPut, "/api/v1/favorites/"+id, nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
		wantError(t, f.do(http.MethodDelete, "/api/v1/favorites/"+id, nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	}

	got := f.favorites()
	if names := favoriteNames(got); names != "Docs,a.txt" {
		t.Fatalf("favorites = %s, want Docs,a.txt (newest star first)", names)
	}
	dir, a := got[0], got[1]
	if !dir.IsDir || dir.ChildCount == nil || *dir.ChildCount != 1 || len(dir.Path) != 0 || dir.SpaceKind != "personal" || !dir.Favorite {
		t.Errorf("Docs = %+v", dir)
	}
	if len(a.Path) != 1 || a.Path[0].Name != "Docs" || a.FavoritedAt != isoTime(10) || !a.Favorite {
		t.Errorf("a.txt = %+v", a)
	}

	// The star on listed nodes: children, the folder itself, one node.
	ch := decodeAs[childrenResponse](t, f.do(http.MethodGet, "/api/v1/spaces/"+strconv.FormatInt(f.alexSpace, 10)+"/children", nil, withCookie(f.alexC)))
	for _, c := range ch.Children {
		if c.Favorite != (c.ID == "dir") {
			t.Errorf("root child %s favorite = %v", c.Name, c.Favorite)
		}
	}
	in := decodeAs[childrenResponse](t, f.do(http.MethodGet, "/api/v1/nodes/dir/children", nil, withCookie(f.alexC)))
	if in.Folder == nil || !in.Folder.Favorite || len(in.Children) != 1 || !in.Children[0].Favorite {
		t.Errorf("Docs listing = %+v", in)
	}
	one := decodeAs[nodeResponse](t, f.do(http.MethodGet, "/api/v1/nodes/a", nil, withCookie(f.alexC)))
	if !one.Node.Favorite {
		t.Error("GET /nodes/a has no star")
	}
	// The admin's star is the admin's: alex's stars are not shown to him.
	ch = decodeAs[childrenResponse](t, f.do(http.MethodGet, "/api/v1/spaces/"+strconv.FormatInt(f.adminSpace, 10)+"/children", nil, withCookie(f.adminC)))
	for _, c := range ch.Children {
		if c.Favorite {
			t.Errorf("admin sees a star on %s", c.Name)
		}
	}

	wantStatus(t, f.do(http.MethodDelete, "/api/v1/favorites/a", nil, withCookie(f.alexC)), http.StatusNoContent)
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/favorites/a", nil, withCookie(f.alexC)), http.StatusNoContent)
	if names := favoriteNames(f.favorites()); names != "Docs" {
		t.Errorf("after unstar = %s", names)
	}
}

// A favorite whose access was removed leaves the list without being
// deleted and comes back with the access; the trash hides it until a
// restore; a delete for good takes it.
func TestFavoritesFollowAccess(t *testing.T) {
	f := newFilesTest(t)
	f.newTeamSpace()
	f.addNode("proj", 200, "", "Projects", true)
	f.addFile("plan", 200, "proj", "plan.txt", "p")
	f.addFile("mine", f.alexSpace, "", "mine.txt", "m")
	f.star("plan")
	f.star("proj")
	f.star("mine")
	all := "Projects,mine.txt,plan.txt"
	f.exec(`UPDATE favorites SET created_at = CASE node_id WHEN 'plan' THEN 1 WHEN 'proj' THEN 3 ELSE 2 END`)
	if names := favoriteNames(f.favorites()); names != all {
		t.Fatalf("favorites = %s", names)
	}

	// Access to the space removed: gone from the list, kept in the base.
	f.exec(`DELETE FROM acl_entries WHERE space_id = 200`)
	if names := favoriteNames(f.favorites()); names != "mine.txt" {
		t.Errorf("without access = %s, want mine.txt", names)
	}
	if n := f.count(`SELECT count(*) FROM favorites`); n != 3 {
		t.Errorf("%d favorites kept, want 3", n)
	}
	f.grant("", "read")
	if names := favoriteNames(f.favorites()); names != all {
		t.Errorf("access back = %s", names)
	}

	// Access removed below the root only: the folder and its file go.
	f.cutInheritance("proj")
	if names := favoriteNames(f.favorites()); names != "mine.txt" {
		t.Errorf("folder cut off = %s", names)
	}
	f.grant("proj", "read")
	if names := favoriteNames(f.favorites()); names != all {
		t.Errorf("folder granted again = %s", names)
	}

	// The trash hides the folder and what it holds; a restore brings them back.
	f.exec(`DELETE FROM acl_entries WHERE space_id = 200`)
	f.exec(`UPDATE nodes SET inherit_acl = 1 WHERE id = 'proj'`)
	f.grant("", "write")
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/proj", nil, withCookie(f.alexC)), http.StatusNoContent)
	if names := favoriteNames(f.favorites()); names != "mine.txt" {
		t.Errorf("in the trash = %s", names)
	}
	wantStatus(t, f.do(http.MethodPost, "/api/v1/nodes/proj/restore", nil, withCookie(f.alexC)), http.StatusOK)
	if names := favoriteNames(f.favorites()); names != all {
		t.Errorf("restored = %s", names)
	}

	// Deleted for good: the favorite goes with the node.
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/mine", nil, withCookie(f.alexC)), http.StatusNoContent)
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/trash/mine", nil, withCookie(f.alexC)), http.StatusNoContent)
	if n := f.count(`SELECT count(*) FROM favorites WHERE node_id = 'mine'`); n != 0 {
		t.Errorf("favorite of a node deleted for good still there")
	}
	if names := favoriteNames(f.favorites()); names != "Projects,plan.txt" {
		t.Errorf("after delete for good = %s", names)
	}
}
