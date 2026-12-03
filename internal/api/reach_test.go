package api

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/space"
)

// reachedIDs runs the reach helper the way a page does for the space spaceID
// and one caller: judge, then the nodes of ids (read from the database, in
// the order given). It returns the ids reached, in order, and joined by ">"
// the names of the folders of the last one's path when there is one.
func (f *filesTest) reachedIDs(person access.Person, spaceID int64, ids ...string) (reached []string, ok bool) {
	f.t.Helper()
	ctx := f.t.Context()
	sp, err := f.srv.q.GetSpace(ctx, spaceID)
	if err != nil {
		f.t.Fatal(err)
	}
	j, ok, err := f.srv.reachJudge(ctx, person, sp)
	if err != nil {
		f.t.Fatal(err)
	}
	if !ok {
		return nil, false
	}
	var nodes []store.Node
	for _, id := range ids {
		got, err := f.srv.q.ListNodesByID(ctx, []string{id})
		if err != nil || len(got) != 1 {
			f.t.Fatalf("node %s: %v (%d rows)", id, err, len(got))
		}
		nodes = append(nodes, got[0])
	}
	r, err := newSpaceReach(ctx, f.srv.q, sp, j)
	if err != nil {
		f.t.Fatal(err)
	}
	got, err := r.Reach(ctx, nodes)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, g := range got {
		reached = append(reached, g.Node.ID)
	}
	return reached, true
}

func (f *filesTest) person(userID int64) access.Person {
	f.t.Helper()
	groups, err := f.srv.q.ListUserGroupIDs(f.t.Context(), userID)
	if err != nil {
		f.t.Fatal(err)
	}
	return access.Person{UserID: userID, GroupIDs: groups, IsAdmin: userID == f.admin.ID}
}

func TestReachInSharedSpace(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.alex.ID)

	f.addFile("top", 200, "", "top.txt", "t")
	// A folder alex lists: its files are reached, and so are those one level
	// further down.
	f.addNode("open", 200, "", "Open", true)
	f.addFile("in-open", 200, "open", "a.txt", "a")
	f.addNode("deep", 200, "open", "Deep", true)
	f.addFile("in-deep", 200, "deep", "b.txt", "b")
	// A folder hidden from alex (no entry for him), with a file and a folder
	// below it: nothing under it is reached, whatever is granted further down.
	f.addNode("hidden", 200, "", "Hidden", true)
	f.exec(`UPDATE nodes SET hidden_without_access = 1, inherit_acl = 0 WHERE id = 'hidden'`)
	f.addFile("in-hidden", 200, "hidden", "c.txt", "c")
	f.addNode("below", 200, "hidden", "Below", true)
	f.addFile("in-below", 200, "below", "d.txt", "d")
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'below', 'user', ?, 'read')`, f.alex.ID)
	// A drop box: alex may put files in it, not list it.
	f.addNode("box", 200, "", "Box", true)
	f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = 'box'`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, 'box', 'user', ?, 'drop')`, f.alex.ID)
	f.addFile("in-box", 200, "box", "e.txt", "e")
	// A trashed folder whose file kept no mark of its own, and a trashed file.
	f.addNode("bin", 200, "", "Bin", true)
	f.exec(`UPDATE nodes SET deleted_at = 5 WHERE id = 'bin'`)
	f.addFile("in-bin", 200, "bin", "f.txt", "f")
	f.addNode("bin2", 200, "bin", "Bin2", true)
	f.addFile("in-bin2", 200, "bin2", "g.txt", "g")
	f.addFile("gone", 200, "open", "gone.txt", "x")
	f.exec(`UPDATE nodes SET deleted_at = 5 WHERE id = 'gone'`)
	// A file read-only for alex only through a folder that is not his: a
	// file whose own node cuts access (no read for alex).
	f.addFile("cut", 200, "open", "cut.txt", "x")
	f.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = 'cut'`)
	// A folder is never reached ("open" is in the batch below).
	ids := []string{"top", "in-open", "in-deep", "in-hidden", "in-below", "in-box", "in-bin", "in-bin2", "gone", "cut", "open"}
	got, ok := f.reachedIDs(f.person(f.alex.ID), 200, ids...)
	if !ok {
		t.Fatal("the space is not judged reachable")
	}
	want := []string{"top", "in-open", "in-deep"}
	if !slices.Equal(got, want) {
		t.Errorf("reached %v, want %v", got, want)
	}

	// The order of the candidates is kept.
	got, _ = f.reachedIDs(f.person(f.alex.ID), 200, "in-deep", "top", "in-open")
	if want := []string{"in-deep", "top", "in-open"}; !slices.Equal(got, want) {
		t.Errorf("reached %v, want %v", got, want)
	}

	// The admin manages the space and reaches what alex does not (but not a
	// trashed file nor a trashed folder's files).
	got, _ = f.reachedIDs(f.person(f.admin.ID), 200, ids...)
	if want := []string{"top", "in-open", "in-deep", "in-hidden", "in-below", "in-box", "cut"}; !slices.Equal(got, want) {
		t.Errorf("the admin reached %v, want %v", got, want)
	}
}

// A space whose root the caller may not list is not read at all.
func TestReachJudgeSkipsWhatIsOutOfSight(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Board', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'drop')`, f.alex.ID)
	f.addFile("b1", 200, "", "b.txt", "b")
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (201, 'Nobody', 'managed')`)
	f.addFile("n1", 201, "", "n.txt", "n")
	for _, id := range []int64{200, 201} {
		if _, ok := f.reachedIDs(f.person(f.alex.ID), id, "b1"); ok && id == 201 {
			t.Errorf("space %d (no access) is judged reachable", id)
		}
	}
	if _, ok := f.reachedIDs(f.person(f.alex.ID), 200, "b1"); ok {
		t.Error("a drop-only root is judged reachable")
	}
}

// Nobody sees another person's personal space through the helper, the admin
// included.
func TestReachOtherPersonalSpace(t *testing.T) {
	f := newFilesTest(t)
	f.addFile("mine", f.alexSpace, "", "mine.txt", "m")
	f.addFile("theirs", f.adminSpace, "", "theirs.txt", "t")

	got, ok := f.reachedIDs(f.person(f.alex.ID), f.alexSpace, "mine")
	if !ok || !slices.Equal(got, []string{"mine"}) {
		t.Errorf("alex's own space: %v, %v", got, ok)
	}
	if got, ok := f.reachedIDs(f.person(f.alex.ID), f.adminSpace, "theirs"); ok || len(got) != 0 {
		t.Errorf("alex reached the admin's personal space: %v, %v", got, ok)
	}
	if got, ok := f.reachedIDs(f.person(f.admin.ID), f.alexSpace, "mine"); ok || len(got) != 0 {
		t.Errorf("the admin reached alex's personal space: %v, %v", got, ok)
	}
}

// reachJudge rules out somebody else's personal space before reading
// anything: the verdict does not rest on access.Effective alone (defence in
// depth), so a grant on it, or the admin role, never costs a query.
func TestReachJudgeSkipsOtherPersonalSpaceUnread(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, NULL, 'user', ?, 'full')`, f.alexSpace, f.admin.ID)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (?, NULL, 'user', ?, 'full')`, f.adminSpace, f.alex.ID)
	ctx := f.t.Context()
	alexSp, err := f.srv.q.GetSpace(ctx, f.alexSpace)
	if err != nil {
		t.Fatal(err)
	}
	adminSp, err := f.srv.q.GetSpace(ctx, f.adminSpace)
	if err != nil {
		t.Fatal(err)
	}

	admin, alex := f.person(f.admin.ID), f.person(f.alex.ID) // read before the spy

	var queries []string
	realQ := f.srv.q
	f.srv.q = store.New(&spyDB{DBTX: f.db, onQuery: func(query string, _ []any) {
		queries = append(queries, queryName(query))
	}})
	defer func() { f.srv.q = realQ }()

	for _, c := range []struct {
		who  access.Person
		sp   store.Space
		name string
	}{
		{admin, alexSp, "the admin, granted, on alex's space"},
		{alex, adminSp, "alex, granted, on the admin's space"},
	} {
		if _, ok, err := f.srv.reachJudge(ctx, c.who, c.sp); err != nil || ok {
			t.Errorf("%s: judged reachable (%v), err %v", c.name, ok, err)
		}
	}
	if len(queries) != 0 {
		t.Errorf("another person's personal space was read: %v", queries)
	}
}

// A cycle in the tree (two folders that hold each other: the schema only
// forbids a folder that is its own parent) shows nothing and ends.
func TestReachFolderCycleShowsNothing(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.alex.ID)
	f.addNode("c1", 200, "", "One", true)
	f.addNode("c2", 200, "c1", "Two", true)
	f.exec(`UPDATE nodes SET parent_id = 'c2' WHERE id = 'c1'`)
	f.addFile("in-c1", 200, "c1", "a.txt", "a")
	f.addFile("in-c2", 200, "c2", "b.txt", "b")

	got, ok := f.reachedIDs(f.person(f.alex.ID), 200, "in-c1", "in-c2")
	if !ok || len(got) != 0 {
		t.Errorf("a file in a folder cycle was reached: %v, %v", got, ok)
	}
	// The admin lists everything, and still reaches nothing in the cycle.
	if got, _ := f.reachedIDs(f.person(f.admin.ID), 200, "in-c1", "in-c2"); len(got) != 0 {
		t.Errorf("the admin reached a file in a folder cycle: %v", got)
	}
}

// A folder whose parent is not there (or a cycle) is judged as nothing at
// all: no path, no chain, not reachable, rather than as if it sat at the root.
func TestReachFolderWithoutParentIsJudgedAsNothing(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.alex.ID)
	f.addNode("orphan", 200, "", "Orphan", true)
	f.addFile("in-orphan", 200, "orphan", "a.txt", "a")
	f.addNode("c1", 200, "", "One", true)
	f.addNode("c2", 200, "c1", "Two", true)
	f.exec(`UPDATE nodes SET parent_id = 'c2' WHERE id = 'c1'`)
	f.addFile("in-c2", 200, "c2", "b.txt", "b")
	// The foreign key makes a missing parent impossible through the API:
	// turn it off on one connection to plant one.
	ctx := f.t.Context()
	conn, err := f.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`PRAGMA foreign_keys = OFF`,
		`UPDATE nodes SET parent_id = 'ghost' WHERE id = 'orphan'`,
		`PRAGMA foreign_keys = ON`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	sp, err := f.srv.q.GetSpace(ctx, 200)
	if err != nil {
		t.Fatal(err)
	}
	j, ok, err := f.srv.reachJudge(ctx, f.person(f.alex.ID), sp)
	if err != nil || !ok {
		t.Fatalf("judge: %v, %v", ok, err)
	}
	r, err := newSpaceReach(ctx, f.srv.q, sp, j)
	if err != nil {
		t.Fatal(err)
	}
	var nodes []store.Node
	for _, id := range []string{"in-orphan", "in-c2"} {
		got, err := f.srv.q.ListNodesByID(ctx, []string{id})
		if err != nil || len(got) != 1 {
			t.Fatal(id, err)
		}
		nodes = append(nodes, got[0])
	}
	got, err := r.Reach(ctx, nodes)
	if err != nil || len(got) != 0 {
		t.Fatalf("reached %d, err %v; want none", len(got), err)
	}
	for _, id := range []string{"orphan", "c1", "c2"} {
		if fo := r.folders[id]; fo.ok || fo.path != nil || fo.chain != nil {
			t.Errorf("folder %s judged as %+v, want nothing", id, fo)
		}
	}
}

func TestReachMountedSpace(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type, root_path) VALUES (300, 'Films', 'mounted', '/mnt/films')`)
	f.exec(`INSERT OR IGNORE INTO mounts (space_id, state) VALUES (300, 'ready')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (300, NULL, 'user', ?, 'read')`, f.alex.ID)
	f.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, rel_path, mtime) VALUES
		('film', 300, NULL, 'film.mkv', 0, 5, 'video/x-matroska', 'film.mkv', 1),
		('dot', 300, NULL, '.hidden.mkv', 0, 5, 'video/x-matroska', '.hidden.mkv', 1),
		('dotdir', 300, NULL, '.cache', 1, 0, '', '.cache', 1),
		('in-dotdir', 300, 'dotdir', 'x.mkv', 0, 5, 'video/x-matroska', '.cache/x.mkv', 1)`)
	alex := f.person(f.alex.ID)
	ids := []string{"film", "dot", "in-dotdir"}

	// Offline (no mounts manager): nothing of it is reachable.
	if got, ok := f.reachedIDs(alex, 300, ids...); ok || len(got) != 0 {
		t.Errorf("offline: %v, %v", got, ok)
	}
	f.srv.openMount = func(int64) (space.Space, error) { return nil, errors.New("offline") }
	if got, ok := f.reachedIDs(alex, 300, ids...); ok || len(got) != 0 {
		t.Errorf("offline by error: %v, %v", got, ok)
	}

	// Online: the dot names are hidden, the folder's files too.
	f.srv.openMount = func(int64) (space.Space, error) { return nil, nil }
	got, ok := f.reachedIDs(alex, 300, ids...)
	if !ok || !slices.Equal(got, []string{"film"}) {
		t.Errorf("online: %v, %v; want only film", got, ok)
	}
	// The mount shows them: all three.
	f.exec(`UPDATE mounts SET show_hidden = 1 WHERE space_id = 300`)
	got, _ = f.reachedIDs(alex, 300, ids...)
	if !slices.Equal(got, ids) {
		t.Errorf("show_hidden: %v, want %v", got, ids)
	}
}

// The same page of candidates costs a bounded number of folder reads, not
// one per file.
func TestReachReadsFoldersByBatch(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.alex.ID)
	f.addNode("d1", 200, "", "One", true)
	f.addNode("d2", 200, "d1", "Two", true)
	var ids []string
	for i := range 20 {
		id := "f" + strings.Repeat("x", i)
		f.addFile(id, 200, "d2", id+".txt", "x")
		ids = append(ids, id)
	}
	var reads int
	ctx := f.t.Context()
	sp, err := f.srv.q.GetSpace(ctx, 200)
	if err != nil {
		t.Fatal(err)
	}
	spy := &spyDB{DBTX: f.db, onQuery: func(query string, _ []any) {
		if queryName(query) == "ListNodesByID" {
			reads++
		}
	}}
	j, _, err := f.srv.reachJudge(ctx, f.person(f.alex.ID), sp)
	if err != nil {
		t.Fatal(err)
	}
	r, err := newSpaceReach(ctx, store.New(spy), sp, j)
	if err != nil {
		t.Fatal(err)
	}
	var nodes []store.Node
	for _, id := range ids {
		got, err := f.srv.q.ListNodesByID(ctx, []string{id})
		if err != nil || len(got) != 1 {
			t.Fatal(id, err)
		}
		nodes = append(nodes, got[0])
	}
	got, err := r.Reach(ctx, nodes)
	if err != nil || len(got) != 20 {
		t.Fatalf("reached %d, err %v", len(got), err)
	}
	if reads != 2 { // the folder of the files, then its parent
		t.Errorf("%d folder reads for 20 files in one folder two levels deep, want 2", reads)
	}
	// Folders are remembered: a second batch reads nothing.
	if _, err := r.Reach(ctx, nodes); err != nil || reads != 2 {
		t.Errorf("a second batch read folders again: %d reads, err %v", reads, err)
	}
}
