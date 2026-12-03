package space

import (
	"os"
	"testing"
)

// A link to a node of a mounted space survives a rescan that keeps the
// node (a rename or a move on the disk, found by the file's identity), and
// turns into a witness when the file leaves the disk. A file copied
// elsewhere then deleted, or replaced at another path, is a new node: its
// links become witnesses (docs/addons.md).
func TestLinksAcrossRescans(t *testing.T) {
	f := newMountFixture(t)
	f.write("docs/a.txt", "v1")
	f.write("b.txt", "b")
	f.full()
	a, b := f.mustNode("docs/a.txt"), f.mustNode("b.txt")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.db.ExecContext(f.ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	links := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := f.db.QueryRowContext(f.ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	exec(`INSERT INTO addons (id) VALUES ('notes')`)
	exec(`INSERT INTO node_links (addon_id, object_id, node_id, space_id) VALUES ('notes', '1', ?, ?), ('notes', '2', ?, ?)`,
		a.ID, f.spaceID, b.ID, f.spaceID)

	must(t, os.MkdirAll(f.abs("arch"), 0o750))
	must(t, os.Rename(f.abs("docs/a.txt"), f.abs("arch/c.txt")))
	f.full()
	if n := f.mustNode("arch/c.txt"); n.ID != a.ID {
		t.Fatalf("the moved file is node %s, was %s", n.ID, a.ID)
	}
	if n := links(`SELECT count(*) FROM node_links WHERE object_id = '1' AND node_id = ?`, a.ID); n != 1 {
		t.Errorf("the link left the moved node (%d)", n)
	}

	must(t, os.Remove(f.abs("b.txt")))
	f.full()
	if n := links(`SELECT count(*) FROM node_links WHERE object_id = '2' AND node_id IS NULL AND node_gone_at IS NOT NULL`); n != 1 {
		t.Errorf("no witness for the file gone from the disk (%d)", n)
	}
	if n := links(`SELECT count(*) FROM node_links`); n != 2 {
		t.Errorf("%d links, want 2", n)
	}
}
