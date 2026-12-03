package space

import (
	"os"
	"testing"
	"time"
)

// flagsOf reads a node's two access flags.
func (f *mfix) flagsOf(t *testing.T, id string) (inherit, hidden bool) {
	t.Helper()
	if err := f.db.QueryRowContext(f.ctx, `SELECT inherit_acl, hidden_without_access FROM nodes WHERE id = ?`, id).Scan(&inherit, &hidden); err != nil {
		t.Fatal(err)
	}
	return inherit, hidden
}

// closeFolder cuts the inheritance of a folder, hides it and gives it one
// entry, as the Permissions window does.
func (f *mfix) closeFolder(t *testing.T, id string) {
	t.Helper()
	f.grant(id)
	if _, err := f.db.ExecContext(f.ctx, `UPDATE nodes SET inherit_acl = 0, hidden_without_access = 1 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
}

// TestScanPermissionsFollowThePath: the permissions of a mounted folder
// follow its path (owner's decision, 2026-11-25). Deleted then created
// again at the same path between two scans, it keeps them all; with a scan
// in between, the new folder is a new node and takes its parent's.
func TestScanPermissionsFollowThePath(t *testing.T) {
	f := newMountFixture(t)
	f.write("team/board/minutes.txt", "m")
	f.full()
	board := f.mustNode("team/board")
	f.closeFolder(t, board.ID)

	must(t, os.RemoveAll(f.abs("team/board")))
	f.write("team/board/other.txt", "o")
	f.full()
	n := f.mustNode("team/board")
	if inherit, hidden := f.flagsOf(t, n.ID); n.ID != board.ID || inherit || !hidden || f.grants(n.ID) != 1 {
		t.Errorf("created again before a scan: id kept %v, inherit %v, hidden %v, grants %d; want all kept",
			n.ID == board.ID, inherit, hidden, f.grants(n.ID))
	}

	must(t, os.RemoveAll(f.abs("team/board")))
	f.full()
	f.write("team/board/third.txt", "t")
	f.full()
	n = f.mustNode("team/board")
	if inherit, hidden := f.flagsOf(t, n.ID); n.ID == board.ID || !inherit || hidden || f.grants(n.ID) != 0 {
		t.Errorf("created again after a scan: new node %v, inherit %v, hidden %v, grants %d; want its parent's",
			n.ID != board.ID, inherit, hidden, f.grants(n.ID))
	}
}

// TestScanRevokeKeepsTheFlags: a folder taken over by its inode only (no
// birth time: Move.Revoke) loses its entries but keeps its two flags, so it
// ends closed (cut, hidden, nobody's entry), never opened to its parent's
// readers.
func TestScanRevokeKeepsTheFlags(t *testing.T) {
	f := newMountFixture(t)
	f.write("old/secret.txt", "s")
	f.full()
	needBirths(t, f, "old")
	old := f.mustNode("old")
	f.closeFolder(t, old.ID)
	must(t, os.RemoveAll(f.abs("old")))
	time.Sleep(2 * time.Millisecond)
	f.write("new/secret.txt", "other")
	f.reuse(old.ID, "new", false)
	f.full()
	n := f.mustNode("new")
	if inherit, hidden := f.flagsOf(t, n.ID); n.ID != old.ID || inherit || !hidden || f.grants(n.ID) != 0 {
		t.Errorf("revoked: id kept %v, inherit %v, hidden %v, grants %d; want kept, cut, hidden, 0",
			n.ID == old.ID, inherit, hidden, f.grants(n.ID))
	}
}

// TestScanKeepsAFolderPermissions: the permissions set on a folder of a
// mounted space (#273) are its entries and its two flags, inheritance cut
// and hidden. A new scan that finds the folder keeps them all, whether the
// folder stayed or was renamed outside Orrby; once the folder is gone from
// the disk they go with its node. A flag lost on a rescan would open a
// closed folder to everyone who reads its parent.
func TestScanKeepsAFolderPermissions(t *testing.T) {
	f := newMountFixture(t)
	f.write("team/board/minutes.txt", "m")
	f.full()
	board := f.mustNode("team/board")
	f.grant(board.ID)
	if _, err := f.db.ExecContext(f.ctx, `UPDATE nodes SET inherit_acl = 0, hidden_without_access = 1 WHERE id = ?`, board.ID); err != nil {
		t.Fatal(err)
	}
	flags := func(id string) (inherit, hidden bool) {
		t.Helper()
		if err := f.db.QueryRowContext(f.ctx, `SELECT inherit_acl, hidden_without_access FROM nodes WHERE id = ?`, id).Scan(&inherit, &hidden); err != nil {
			t.Fatal(err)
		}
		return inherit, hidden
	}

	f.full() // nothing changed on the disk
	if inherit, hidden := flags(board.ID); inherit || !hidden || f.grants(board.ID) != 1 {
		t.Errorf("after a rescan: inherit %v, hidden %v, grants %d", inherit, hidden, f.grants(board.ID))
	}

	must(t, os.Rename(f.abs("team/board"), f.abs("team/direction")))
	f.full()
	n := f.mustNode("team/direction")
	if inherit, hidden := flags(n.ID); n.ID != board.ID || inherit || !hidden || f.grants(n.ID) != 1 {
		t.Errorf("after an outside rename: id kept %v, inherit %v, hidden %v, grants %d", n.ID == board.ID, inherit, hidden, f.grants(n.ID))
	}

	must(t, os.RemoveAll(f.abs("team/direction")))
	f.full()
	if f.grants(board.ID) != 0 || f.node("team/direction").ID != "" {
		t.Error("a folder gone from the disk kept its node or its entries")
	}
}
