package api

// Rules found in review: changing a node needs rights on the node and on
// everything under it, trash items are judged one by one, and the depth of
// folders is limited.

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

// newTeamSpace adds a shared space 200 where alex has write at the root.
func (f *filesTest) newTeamSpace() {
	f.t.Helper()
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.grant("", "write")
}

// grant gives alex a level on a node of space 200 ("" for its root).
func (f *filesTest) grant(node, level string) {
	f.t.Helper()
	var n any
	if node != "" {
		n = node
	}
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, ?, 'user', ?, ?)`,
		n, f.alex.ID, level)
}

// cutInheritance makes a node of space 200 ignore the entries above it.
func (f *filesTest) cutInheritance(node string) {
	f.t.Helper()
	f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = ?`, node)
}

// A folder that gives alex read only cannot be renamed, moved or trashed by
// him, even with write in the folder it is in; nor can a folder holding one.
func TestChangeNeedsRightsOnTheNode(t *testing.T) {
	f := newFilesTest(t)
	f.newTeamSpace()
	f.addNode("locked", 200, "", "Locked", true)
	f.cutInheritance("locked")
	f.grant("locked", "read")
	f.addNode("open", 200, "", "Open", true)
	f.addNode("inner", 200, "open", "Inner", true)
	f.cutInheritance("inner")
	f.grant("inner", "read")
	f.addNode("dest", 200, "", "Dest", true)
	before := f.snapshot()

	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPatch, "/api/v1/nodes/locked", map[string]any{"name": "Mine"}},
		{http.MethodPatch, "/api/v1/nodes/locked", map[string]any{"parentId": "dest"}},
		{http.MethodDelete, "/api/v1/nodes/locked", nil},
		// Open is alex's to change, Inner under it is not.
		{http.MethodPatch, "/api/v1/nodes/open", map[string]any{"parentId": "dest"}},
		{http.MethodDelete, "/api/v1/nodes/open", nil},
	} {
		t.Run(c.method+" "+c.path, func(t *testing.T) {
			wantError(t, f.do(c.method, c.path, c.body, withCookie(f.alexC)), http.StatusForbidden, "forbidden")
		})
	}
	if after := f.snapshot(); after != before {
		t.Fatalf("nodes changed:\nbefore %s\nafter  %s", before, after)
	}
	// Renaming Open does not touch what is under it.
	wantStatus(t, f.do(http.MethodPatch, "/api/v1/nodes/open", map[string]any{"name": "Opened"}, withCookie(f.alexC)), http.StatusOK)
	// With write on Inner, Open can go.
	f.exec(`UPDATE acl_entries SET level = 'write' WHERE node_id = 'inner'`)
	wantStatus(t, f.do(http.MethodPatch, "/api/v1/nodes/open", map[string]any{"parentId": "dest"}, withCookie(f.alexC)), http.StatusOK)
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/open", nil, withCookie(f.alexC)), http.StatusNoContent)
	if !f.deletedAt("inner").Valid {
		t.Error("Inner should be trashed with Open")
	}
}

func TestCanChangeNode(t *testing.T) {
	managed := store.Space{Type: "managed"}
	for _, c := range []struct {
		parent, node access.Level
		want         error
	}{
		{access.Write, access.Write, nil},
		{access.Write, access.Read, errForbidden},
		{access.Read, access.Write, errForbidden},
		{access.Full, access.Drop, errForbidden},
	} {
		na := nodeAccess{Parent: folderAccess{Space: managed, Level: c.parent}, Level: c.node}
		if got := canChangeNode(na); got != c.want { //nolint:errorlint // sentinel identity
			t.Errorf("canChangeNode(parent %v, node %v) = %v, want %v", c.parent, c.node, got, c.want)
		}
	}
}

func TestCanChangeSubtree(t *testing.T) {
	sp := store.Space{Type: "managed"}
	p := access.Person{UserID: 7}
	write := access.Chain{{Entries: []access.Entry{{Type: access.User, ID: 7, Level: access.Write}}, InheritACL: true}}
	node := func(id, parent string, inherit bool) store.Node {
		return store.Node{ID: id, ParentID: sql.NullString{String: parent, Valid: parent != ""}, InheritAcl: inherit}
	}
	readOnC := []store.AclEntry{{SpaceID: 200, NodeID: sql.NullString{String: "c", Valid: true},
		PrincipalType: "user", PrincipalID: 7, Level: "read"}}
	for _, c := range []struct {
		name    string
		nodes   []store.Node
		entries []store.AclEntry
		want    error
	}{
		{"inherited write", []store.Node{node("a", "", true), node("b", "a", true), node("c", "b", true)}, readOnC, nil},
		{"cut to read below", []store.Node{node("a", "", true), node("b", "a", true), node("c", "b", false)}, readOnC, errForbidden},
		{"cut to nothing", []store.Node{node("a", "", true), node("c", "a", false)}, nil, errForbidden},
		{"outside the subtree", []store.Node{node("a", "", true), node("c", "x", false)}, nil, nil},
	} {
		if got := canChangeSubtree(p, sp, c.nodes, write, newACLIndex(c.entries)); got != c.want { //nolint:errorlint // sentinel identity
			t.Errorf("%s: canChangeSubtree = %v, want %v", c.name, got, c.want)
		}
	}
}

// Each trash item is judged on its own, through the folders it was in: alex
// sees and acts on what he would see and may change there, nothing else.
func TestTrashItemsJudgedOneByOne(t *testing.T) {
	f := newFilesTest(t)
	f.newTeamSpace()
	f.addNode("hr", 200, "", "HR", true)
	f.exec(`UPDATE nodes SET hidden_without_access = 1, inherit_acl = 0 WHERE id = 'hr'`)
	f.addFile("pay", 200, "hr", "pay.csv", "salaries")
	f.addNode("mixed", 200, "", "Mixed", true)
	f.addNode("inner", 200, "mixed", "Inner", true)
	f.cutInheritance("inner")
	f.grant("inner", "read")
	f.addFile("ok", 200, "", "ok.txt", "ok")
	f.addNode("ro", 200, "", "ReadOnly", true)
	f.cutInheritance("ro")
	f.grant("ro", "read")
	f.addNode("w", 200, "ro", "Writable", true)
	f.grant("w", "write")
	f.addFile("deep", 200, "w", "deep.txt", "deep")
	f.exec(`UPDATE nodes SET deleted_at = 5 WHERE id IN ('pay', 'mixed', 'inner', 'ok', 'deep')`)

	rec := f.do(http.MethodGet, "/api/v1/trash", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	items := decodeAs[trashBody](t, rec).Items
	if got := names(itemNodes(items)); got != "deep.txt,ok.txt" {
		t.Fatalf("alex's trash = %s; want deep.txt and ok.txt", got)
	}
	for _, id := range []string{"pay", "mixed"} {
		wantError(t, f.do(http.MethodPost, "/api/v1/nodes/"+id+"/restore", nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
		wantError(t, f.do(http.MethodDelete, "/api/v1/trash/"+id, nil, withCookie(f.alexC)), http.StatusNotFound, "not_found")
	}
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/trash", nil, withCookie(f.alexC)), http.StatusNoContent)
	if c := f.count(`SELECT count(*) FROM nodes WHERE id IN ('pay', 'mixed', 'inner')`); c != 3 {
		t.Errorf("emptying alex's trash deleted %d items that are not his", 3-c)
	}
	if c := f.count(`SELECT count(*) FROM nodes WHERE id IN ('ok', 'deep')`); c != 0 {
		t.Errorf("%d of alex's items left after emptying his trash", c)
	}
	// The admin sees everything.
	rec = f.do(http.MethodGet, "/api/v1/trash", nil, withCookie(f.adminC))
	if got := names(itemNodes(decodeAs[trashBody](t, rec).Items)); got != "Mixed,pay.csv" {
		t.Errorf("admin's trash = %s; want Mixed and pay.csv", got)
	}
}

// Two trashings in the same second stay apart: restoring a folder brings
// back what was trashed with it, not what was trashed on its own just before.
func TestTrashBatchesInOneSecond(t *testing.T) {
	f := newFilesTest(t)
	f.addNode("a", f.alexSpace, "", "A", true)
	f.addNode("b", f.alexSpace, "a", "B", true)
	f.addNode("x", f.alexSpace, "a", "x", true)
	do := func(method, path string, body any, want int) {
		t.Helper()
		wantStatus(t, f.do(method, path, body, withCookie(f.alexC)), want)
	}
	// The clock does not move: everything happens in the same second.
	do(http.MethodDelete, "/api/v1/nodes/b", nil, http.StatusNoContent)
	do(http.MethodDelete, "/api/v1/nodes/x", nil, http.StatusNoContent)
	do(http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": f.alexSpace, "parentId": "a", "name": "x"}, http.StatusCreated)
	do(http.MethodDelete, "/api/v1/nodes/a", nil, http.StatusNoContent)

	do(http.MethodPost, "/api/v1/nodes/a/restore", nil, http.StatusOK)
	if !f.deletedAt("b").Valid || !f.deletedAt("x").Valid {
		t.Fatal("B and the old x were trashed on their own: they should stay in the trash")
	}
	rec := f.do(http.MethodGet, "/api/v1/nodes/a/children", nil, withCookie(f.alexC))
	if got := names(decodeAs[childrenResponse](t, rec).Children); got != "x" {
		t.Errorf("A holds %s, want the new x only", got)
	}
	rec = f.do(http.MethodGet, "/api/v1/trash", nil, withCookie(f.alexC))
	if got := names(itemNodes(decodeAs[trashBody](t, rec).Items)); got != "B,x" {
		t.Errorf("trash = %s, want B and x", got)
	}
	// The old x comes back next to the new one.
	rec = f.do(http.MethodPost, "/api/v1/nodes/x/restore", nil, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	if n := decodeAs[nodeBody](t, rec).Node; n.Name != "x (2)" {
		t.Errorf("restored x as %q, want x (2)", n.Name)
	}
	if c := f.count(`SELECT count(*) FROM nodes WHERE trash_batch IS NOT NULL AND deleted_at IS NULL`); c != 0 {
		t.Errorf("%d live nodes keep a trash batch", c)
	}
}

// nest adds n nested folders in alex's space under parent ("" for the root),
// named prefix0, prefix1...; it returns the deepest one's id.
func (f *filesTest) nest(parent, prefix string, n int) string {
	f.t.Helper()
	for i := range n {
		id := prefix + strconv.Itoa(i)
		f.addNode(id, f.alexSpace, parent, id, true)
		parent = id
	}
	return parent
}

func wantTooDeep(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if d := wantError(t, rec, http.StatusUnprocessableEntity, "validation"); d.Fields["parentId"] != "invalid" {
		t.Errorf("fields = %v, want parentId: invalid", d.Fields)
	}
}

// Folders go 64 levels deep at most, whether created, moved or restored.
func TestFolderDepthLimit(t *testing.T) {
	f := newFilesTest(t)
	create := func(parent string) *httptest.ResponseRecorder {
		return f.do(http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": f.alexSpace, "parentId": parent, "name": "New"},
			withCookie(f.alexC))
	}
	move := func(id, parent string) *httptest.ResponseRecorder {
		return f.do(http.MethodPatch, "/api/v1/nodes/"+id, map[string]any{"parentId": parent}, withCookie(f.alexC))
	}
	d63 := f.nest("", "d", 63) // d62 is 63 deep
	rec := create(d63)
	wantStatus(t, rec, http.StatusCreated)
	d64 := decodeAs[nodeBody](t, rec).Node.ID
	wantTooDeep(t, create(d64))

	// A folder holding a folder fits into d61 (62 deep), not into d62. What
	// is trashed inside counts: it is still there.
	f.nest("", "m", 2)
	wantTooDeep(t, move("m0", "d62"))
	f.addNode("m2", f.alexSpace, "m1", "m2", true)
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'm2'`)
	wantTooDeep(t, move("m0", "d61"))
	f.exec(`DELETE FROM nodes WHERE id = 'm2'`)
	wantStatus(t, move("m0", "d61"), http.StatusOK)
	// A file goes anywhere.
	f.addFile("file", f.alexSpace, "", "f.txt", "x")
	wantStatus(t, move("file", d64), http.StatusOK)

	// A tree made deeper before the limit cannot get a folder back that deep.
	x65 := f.nest("", "x", 66)
	f.exec(`UPDATE nodes SET deleted_at = 1, trash_batch = 'b' WHERE id = ?`, x65)
	wantTooDeep(t, f.do(http.MethodPost, "/api/v1/nodes/"+x65+"/restore", nil, withCookie(f.alexC)))
}

func TestCheckDepth(t *testing.T) {
	for _, c := range []struct {
		parent, height int
		ok             bool
	}{
		{0, 64, true}, {0, 65, false}, {63, 1, true}, {64, 1, false}, {64, 0, true}, {62, 2, true}, {63, 2, false},
	} {
		if err := checkDepth(c.parent, c.height); (err == nil) != c.ok {
			t.Errorf("checkDepth(%d, %d) = %v, want ok %v", c.parent, c.height, err, c.ok)
		}
	}
	row := func(depth int64, dir bool) store.SubtreeNodesRow {
		return store.SubtreeNodesRow{Node: store.Node{IsDir: dir}, Depth: depth}
	}
	for _, c := range []struct {
		rows []store.SubtreeNodesRow
		want int
	}{
		{[]store.SubtreeNodesRow{row(0, false)}, 0},
		{[]store.SubtreeNodesRow{row(0, true)}, 1},
		{[]store.SubtreeNodesRow{row(0, true), row(1, true), row(2, false)}, 2},
	} {
		if got := folderHeight(c.rows); got != c.want {
			t.Errorf("folderHeight(%v) = %d, want %d", c.rows, got, c.want)
		}
	}
}

// A tree deeper than SQLite's limit on nested cascades is purged, and so is
// everything else: one item does not hold up the others.
func TestPurgeDeepTree(t *testing.T) {
	if testing.Short() {
		t.Skip("2 trees of 1,100 nested folders: the long-tests job runs it")
	}
	f := newFilesTest(t)
	f.nest("", "z", 1100)
	f.exec(`UPDATE nodes SET deleted_at = 1, trash_batch = 'deep' WHERE id LIKE 'z%'`)
	k := f.addFile("other", f.alexSpace, "", "other.txt", "x")
	f.exec(`UPDATE nodes SET deleted_at = 2, trash_batch = 'other' WHERE id = 'other'`)
	f.srv.PurgeTrash(t.Context(), time.Hour)
	if c := f.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, f.alexSpace); c != 0 {
		t.Errorf("%d nodes left after the purge, want 0", c)
	}
	if !f.blobGone(k) {
		t.Error("other.txt's blob should be deleted")
	}

	// Emptying the trash the same way.
	f.nest("", "y", 1100)
	f.exec(`UPDATE nodes SET deleted_at = 3, trash_batch = 'deep2' WHERE id LIKE 'y%'`)
	f.addFile("other2", f.alexSpace, "", "other2.txt", "x")
	f.exec(`UPDATE nodes SET deleted_at = 4, trash_batch = 'other2' WHERE id = 'other2'`)
	wantStatus(t, f.do(http.MethodDelete, "/api/v1/trash", nil, withCookie(f.alexC)), http.StatusNoContent)
	if c := f.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, f.alexSpace); c != 0 {
		t.Errorf("%d nodes left after emptying the trash, want 0", c)
	}
}

func TestPurgeable(t *testing.T) {
	if purgeable(store.Node{}, 10) || !purgeable(store.Node{DeletedAt: sql.NullInt64{Int64: 9, Valid: true}}, 10) ||
		purgeable(store.Node{DeletedAt: sql.NullInt64{Int64: 10, Valid: true}}, 10) {
		t.Error("purgeable: want trashed before the time only")
	}
}

// A folder's childCount counts what alex would see when he opens it.
func TestChildCountCountsWhatTheCallerSees(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.grant("", "read")
	f.addNode("pub", 200, "", "Public", true)
	f.addFile("a", 200, "pub", "a.txt", "a")
	f.addNode("secret", 200, "pub", "Secret", true)
	f.exec(`UPDATE nodes SET hidden_without_access = 1, inherit_acl = 0 WHERE id = 'secret'`)
	f.addNode("box", 200, "", "Box", true)
	f.cutInheritance("box")
	f.grant("box", "drop")
	f.addFile("b", 200, "box", "b.txt", "b")
	count := func(n *nodeJSON) int64 {
		t.Helper()
		if n == nil || n.ChildCount == nil {
			t.Fatalf("no childCount in %+v", n)
		}
		return *n.ChildCount
	}

	rec := f.do(http.MethodGet, spacePath(200), nil, withCookie(f.alexC))
	root := decodeAs[childrenResponse](t, rec)
	if names(root.Children) != "Box,Public" || count(&root.Children[0]) != 0 || count(&root.Children[1]) != 1 {
		t.Errorf("root = %+v; want Box with 0 and Public with 1", root.Children)
	}
	rec = f.do(http.MethodGet, "/api/v1/nodes/pub", nil, withCookie(f.alexC))
	if n := decodeAs[nodeResponse](t, rec).Node; count(&n) != 1 {
		t.Errorf("GET Public: childCount %d, want 1", count(&n))
	}
	rec = f.do(http.MethodGet, "/api/v1/nodes/pub/children", nil, withCookie(f.alexC))
	if got := decodeAs[childrenResponse](t, rec); count(got.Folder) != 1 || len(got.Children) != 1 {
		t.Errorf("Public's listing: childCount %d and %d children, want 1 and 1", count(got.Folder), len(got.Children))
	}
	// The admin sees both.
	rec = f.do(http.MethodGet, "/api/v1/nodes/pub", nil, withCookie(f.adminC))
	if n := decodeAs[nodeResponse](t, rec).Node; count(&n) != 2 {
		t.Errorf("GET Public as admin: childCount %d, want 2", count(&n))
	}
}

func TestVisibleChildren(t *testing.T) {
	sp := store.Space{Type: "managed"}
	p := access.Person{UserID: 7}
	read := access.Chain{{Entries: []access.Entry{{Type: access.User, ID: 7, Level: access.Read}}}}
	drop := access.Chain{{Entries: []access.Entry{{Type: access.User, ID: 7, Level: access.Drop}}}}
	children := []store.Node{{ID: "a", InheritAcl: true}, {ID: "h", HiddenWithoutAccess: true}}
	if got := visibleChildren(p, sp, read, children, aclIndex{}); len(got) != 1 || got[0].ID != "a" {
		t.Errorf("with read: %v, want a only", got)
	}
	if got := visibleChildren(p, sp, drop, children, aclIndex{}); len(got) != 0 {
		t.Errorf("with drop: %v, want none", got)
	}
}

func itemNodes(items []trashItemJSON) []nodeJSON {
	out := make([]nodeJSON, len(items))
	for i, it := range items {
		out[i] = it.nodeJSON
	}
	return out
}

func TestTrashItemAllowed(t *testing.T) {
	sp := store.Space{Type: "managed"}
	p := access.Person{UserID: 7}
	write := access.Node{Entries: []access.Entry{{Type: access.User, ID: 7, Level: access.Write}}, InheritACL: true}
	item := []store.Node{{ID: "n"}}
	for _, c := range []struct {
		name  string
		sp    store.Space
		chain access.Chain
		want  bool
	}{
		{"write", sp, access.Chain{{InheritACL: true}, write}, true},
		{"read only", sp, access.Chain{{InheritACL: true}, {Entries: []access.Entry{{Type: access.User, ID: 7, Level: access.Read}}}}, false},
		{"in a hidden folder", sp, access.Chain{{InheritACL: true}, {HiddenWithoutAccess: true}, write}, false},
		{"read-only space", store.Space{Type: "managed", ReadOnly: true}, access.Chain{{InheritACL: true}, write}, false},
	} {
		if got := trashItemAllowed(p, c.sp, c.chain, item, aclIndex{}); got != c.want {
			t.Errorf("%s: trashItemAllowed = %v, want %v", c.name, got, c.want)
		}
	}
}
