package api

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"testing"
	"time"
)

// hiddenHandWorld adds hand-made hidden sub-trees to searchWorld (the
// counter-check of #151): a granted folder between a cut folder and its
// file, a cut folder inside a granted branch, blocked and drop-only folders,
// a trashed folder with live children, and a dot folder of a mount hiding a
// visible folder. Every name holds "zqx".
func hiddenHandWorld(t *testing.T) *filesTest {
	f := searchWorld(t)
	const sp = 700
	al := f.alex.ID
	ent := func(node, kind string, id int64, level string) {
		f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (700, ?, ?, ?, ?)`, node, kind, id, level)
	}
	cut := func(id string) { f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = ?`, id) }
	// E1: a granted folder between a cut folder and the file, 3 levels under.
	f.addNode("x-cut", sp, "", "zqx-cut", true)
	cut("x-cut")
	f.addNode("x-cutfile", sp, "x-cut", "zqx-cutfile.txt", false)
	f.addNode("x-mid", sp, "x-cut", "zqx-mid", true)
	cut("x-mid")
	ent("x-mid", "user", al, "read")
	f.addNode("x-sub", sp, "x-mid", "zqx-sub", true)
	f.addNode("x-deep", sp, "x-sub", "zqx-deep", true)
	f.addNode("x-deepfile", sp, "x-deep", "zqx-deepfile.txt", false)
	// Visible granted branch, with a cut one inside.
	f.addNode("x-gr", sp, "", "zqx-gr", true)
	cut("x-gr")
	ent("x-gr", "user", al, "read")
	f.addNode("x-sub2", sp, "x-gr", "zqx-sub2", true)
	f.addNode("x-deep2", sp, "x-sub2", "zqx-deep2", true)
	f.addNode("x-vis", sp, "x-deep2", "zqx-vis-deepfile.txt", false)
	f.addNode("x-icut", sp, "x-deep2", "zqx-inner-cut", true)
	cut("x-icut")
	f.addNode("x-ifile", sp, "x-icut", "zqx-innerfile.txt", false)
	f.addNode("x-root", sp, "", "zqx-rootfile.txt", false)
	// E4: blocked ('none') and drop-only folders.
	f.addNode("x-none", sp, "", "zqx-none", true)
	cut("x-none")
	ent("x-none", "user", al, "none")
	f.addNode("x-nonefile", sp, "x-none", "zqx-nonefile.txt", false)
	f.exec(`INSERT INTO groups (id, name) VALUES (90, 'Compta')`)
	f.exec(`INSERT INTO group_members (group_id, user_id) VALUES (90, ?)`, al)
	f.addNode("x-drop", sp, "", "zqx-drop", true)
	cut("x-drop")
	ent("x-drop", "group", 90, "drop")
	f.addNode("x-dropfile", sp, "x-drop", "zqx-dropfile.txt", false)
	// E2: trashed folder with live children, in alex's space.
	a := f.alexSpace
	f.addNode("x-tdir", a, "", "zqx-tdir", true)
	f.addNode("x-tlive", a, "x-tdir", "zqx-live-in-trash.txt", false)
	f.addNode("x-tsub", a, "x-tdir", "zqx-tsub", true)
	f.addNode("x-tdeep", a, "x-tsub", "zqx-tdeep.txt", false)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'x-tdir'`)
	// E3: dot dir of the mount hiding names, visible dir under it.
	m := f.mountedSpace
	f.exec(`INSERT INTO nodes (id, space_id, name, is_dir, rel_path) VALUES ('x-mdot', ?, '.zqx-hid', 1, '.zqx-hid'),
		('x-msub', ?, 'zqx-msub', 1, '.zqx-hid/zqx-msub'), ('x-mdeep', ?, 'zqx-mdeep.mkv', 0, '.zqx-hid/zqx-msub/zqx-mdeep.mkv'),
		('x-mok', ?, 'zqx-mok.mkv', 0, 'zqx-mok.mkv')`, m, m, m, m)
	f.exec(`UPDATE nodes SET parent_id = 'x-mdot' WHERE id = 'x-msub'`)
	f.exec(`UPDATE nodes SET parent_id = 'x-msub' WHERE id = 'x-mdeep'`)
	return f
}

// searchNamesOf lists the names of a page of results, sorted.
func searchNamesOf(b searchBody) []string {
	out := append(placedNames(b.Files), placedNames(b.Folders)...)
	sort.Strings(out)
	return out
}

// searchPages follows the cursor to the last page and returns every name,
// sorted, with the number of pages.
func (f *filesTest) searchPages(c *http.Cookie, q string, limit int) ([]string, int) {
	f.t.Helper()
	var all []string
	cursor := ""
	for i := 0; i < 60; i++ {
		extra := []string{fmt.Sprintf("limit=%d", limit)}
		if cursor != "" {
			extra = append(extra, "cursor="+cursor)
		}
		p := f.search(c, q, extra...)
		all = append(all, searchNamesOf(p)...)
		if p.NextCursor == nil {
			sort.Strings(all)
			return all, i + 1
		}
		cursor = *p.NextCursor
	}
	f.t.Fatal("too many pages")
	return nil, 0
}

// TestSearchHiddenHandCases: alex finds exactly the names they may reach,
// in 2 and 3 letters and page by page; the administrator finds every name
// of the team space but none of alex's trash.
func TestSearchHiddenHandCases(t *testing.T) {
	f := hiddenHandWorld(t)
	wantAlex := []string{"zqx-deep2", "zqx-gr", "zqx-mok.mkv", "zqx-rootfile.txt", "zqx-sub2", "zqx-vis-deepfile.txt"}
	for _, q := range []string{"zqx", "qx"} {
		got := searchNamesOf(f.search(f.alexC, q))
		// "qx" matches the same set (all names contain zqx).
		if !slices.Equal(got, wantAlex) {
			t.Errorf("alex %q: %q\n want %q", q, got, wantAlex)
		}
		for _, lim := range []int{1, 2, 3} {
			pg, n := f.searchPages(f.alexC, q, lim)
			if !slices.Equal(pg, wantAlex) {
				t.Errorf("alex %q paged by %d (%d pages): %q", q, lim, n, pg)
			}
		}
	}
	// the admin: everything
	adm := searchNamesOf(f.search(f.adminC, "zqx"))
	t.Logf("admin sees %d: %q", len(adm), adm)
	adm2 := searchNamesOf(f.search(f.adminC, "qx"))
	if !slices.Equal(adm, adm2) {
		t.Errorf("admin 3 vs 2 letters differ: %q vs %q", adm, adm2)
	}
	for _, must := range []string{"zqx-deepfile.txt", "zqx-nonefile.txt", "zqx-dropfile.txt", "zqx-innerfile.txt", "zqx-cutfile.txt", "zqx-rootfile.txt"} {
		if !slices.Contains(adm, must) {
			t.Errorf("admin misses %q", must)
		}
	}
	// the admin does not see alex's trashed folder content
	for _, bad := range []string{"zqx-live-in-trash.txt", "zqx-tdeep.txt", "zqx-tdir"} {
		if slices.Contains(adm, bad) {
			t.Errorf("admin sees trashed %q", bad)
		}
	}
	// the admin by page
	pg, n := f.searchPages(f.adminC, "qx", 2)
	if !slices.Equal(pg, adm) {
		t.Errorf("admin paged (%d pages): %q vs %q", n, pg, adm)
	}
}

// TestSearchScanForgetsOnAGroupChange: a refused change keeps the cached
// scan, joining a group drops it (the folder shows at once), leaving the
// group hides it again.
func TestSearchScanForgetsOnAGroupChange(t *testing.T) {
	f := hiddenHandWorld(t)
	f.exec(`INSERT INTO groups (id, name) VALUES (91, 'Vis')`)
	f.addNode("x-gcut", 700, "", "zqx-gcut", true)
	f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = 'x-gcut'`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (700, 'x-gcut', 'group', 91, 'read')`)
	f.addNode("x-gfile", 700, "x-gcut", "zqx-gfile.txt", false)
	has := func() bool { return slices.Contains(searchNamesOf(f.search(f.alexC, "qx")), "zqx-gfile.txt") }
	if has() {
		t.Fatal("alex sees the group's folder before")
	}
	if n := len(f.srv.searchScans.entries); n != 1 {
		t.Fatalf("entries after first search: %d", n)
	}
	// refused
	rec := f.do(http.MethodPatch, "/api/v1/admin/groups/91", map[string]any{"memberIds": []int64{f.alex.ID}}, withCookie(f.alexC))
	if rec.Code < 400 {
		t.Fatalf("alex patched a group: %d", rec.Code)
	}
	if n := len(f.srv.searchScans.entries); n != 1 {
		t.Errorf("entries after a refused change: %d, want 1", n)
	}
	if has() {
		t.Error("visible after a refused change")
	}
	// accepted
	rec = f.do(http.MethodPatch, "/api/v1/admin/groups/91", map[string]any{"memberIds": []int64{f.alex.ID}}, withCookie(f.adminC))
	wantStatus(t, rec, http.StatusOK)
	if n := len(f.srv.searchScans.entries); n != 0 {
		t.Errorf("entries after a group change: %d, want 0", n)
	}
	if !has() {
		t.Error("not visible after joining the group")
	}
	// removed again
	rec = f.do(http.MethodPatch, "/api/v1/admin/groups/91", map[string]any{"memberIds": []int64{}}, withCookie(f.adminC))
	wantStatus(t, rec, http.StatusOK)
	if has() {
		t.Error("still visible after leaving the group")
	}
}

// TestSearchScanDropsAScanFromBeforeAChange: a scan that started before a
// change of rights is not kept, a fresh one is.
func TestSearchScanDropsAScanFromBeforeAChange(t *testing.T) {
	var c searchScanCache
	gen := c.generation()
	c.forget()
	c.put("k", 1, gen, time.Now(), []searchCandidate{{nodeID: "a"}})
	if len(c.entries) != 0 {
		t.Errorf("a scan started before forget was kept")
	}
	if _, ok := c.get("k", 1, time.Now()); ok {
		t.Error("and found")
	}
	c.put("k", 1, c.generation(), time.Now(), nil)
	if len(c.entries) != 1 {
		t.Error("a fresh scan is not kept")
	}
}
