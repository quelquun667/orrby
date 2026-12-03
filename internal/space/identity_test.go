package space

import (
	"bytes"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

// needBirths skips a test on a file system without birth times.
func needBirths(t *testing.T, f *mfix, rel string) {
	t.Helper()
	if f.mustNode(rel).FsBtimeNs.Int64 == 0 {
		t.Skip("no birth time on this file system")
	}
}

// A folder created on the inode of a deleted one: with birth times it is a
// new node; without, it takes the node over but loses its access entries,
// and the log says so.
func TestScanFolderInodeReuse(t *testing.T) {
	for _, births := range []bool{true, false} {
		t.Run(map[bool]string{true: "birth times", false: "no birth time"}[births], func(t *testing.T) {
			f := newMountFixture(t)
			var logs bytes.Buffer
			f.sc.Log = slog.New(slog.NewTextHandler(&logs, nil))
			f.write("old/secret.txt", "s")
			f.write("keep.txt", "k")
			f.full()
			needBirths(t, f, "old")
			old, secret := f.mustNode("old"), f.mustNode("old/secret.txt")
			f.grant(old.ID)
			f.grant(secret.ID)
			must(t, os.RemoveAll(f.abs("old")))
			time.Sleep(2 * time.Millisecond)
			f.write("new/secret.txt", "other")
			f.reuse(old.ID, "new", births)
			f.full()
			n := f.mustNode("new")
			if births && (n.ID == old.ID || f.grants(n.ID) != 0) {
				t.Errorf("new folder took the deleted one's node (grants %d)", f.grants(n.ID))
			}
			if !births && (n.ID != old.ID || f.grants(n.ID) != 0) {
				t.Errorf("without birth time: id kept %v, grants %d; want kept, 0", n.ID == old.ID, f.grants(n.ID))
			}
			if !births && !strings.Contains(logs.String(), "inode only") {
				t.Errorf("no log line for the removed access entries: %q", logs.String())
			}
			// Without birth time the file below keeps the node by its path
			// (it cannot be told from the same folder moved), not the rights.
			if s := f.mustNode("new/secret.txt"); (births && s.ID == secret.ID) || f.grants(s.ID) != 0 {
				t.Errorf("the new folder's file inherited the deleted file's node or rights (grants %d)", f.grants(s.ID))
			}
			if f.node("old").ID != "" {
				t.Error("old still indexed")
			}
		})
	}
}

// With birth times, a file renamed then edited before the next scan keeps
// its node; a file replaced at its path by an editor (new inode) keeps it
// too, by its path.
func TestScanRenamedThenEditedKeepsItsNode(t *testing.T) {
	f := newMountFixture(t)
	f.write("a.txt", "a")
	f.full()
	needBirths(t, f, "a.txt")
	a := f.mustNode("a.txt")
	f.grant(a.ID)
	must(t, os.Rename(f.abs("a.txt"), f.abs("b.txt")))
	time.Sleep(2 * time.Millisecond)
	must(t, os.WriteFile(f.abs("b.txt"), []byte("a longer content"), 0o600))
	f.full()
	if b := f.mustNode("b.txt"); b.ID != a.ID || f.grants(a.ID) != 1 {
		t.Errorf("renamed then edited: id %s (was %s), grants %d", b.ID, a.ID, f.grants(a.ID))
	}
	f.write("b.txt.tmp", "saved")
	must(t, os.Rename(f.abs("b.txt.tmp"), f.abs("b.txt")))
	f.full()
	b := f.mustNode("b.txt")
	if b.ID != a.ID || f.grants(a.ID) != 1 {
		t.Errorf("replaced at its path: id %s (was %s)", b.ID, a.ID)
	}
	fi, _ := os.Lstat(f.abs("b.txt"))
	if id, _ := FileIDOf(fi); b.FsIno.Int64 != int64(id.Ino) { //nolint:gosec // test
		t.Error("the new inode was not recorded")
	}
}

// "mv a.txt a.txt~" then a new a.txt (Emacs' backup): the node stays with
// the path, the backup is a new item, the scan does not fail, in one folder
// or across two folders scanned in either order.
func TestScanBackupByRename(t *testing.T) {
	f := newMountFixture(t)
	f.write("a.txt", "v1")
	f.full()
	a := f.mustNode("a.txt")
	f.grant(a.ID)
	must(t, os.Rename(f.abs("a.txt"), f.abs("a.txt~")))
	f.write("a.txt", "v2")
	f.full()
	if p := f.sc.Progress(); p.State != StateReady {
		t.Fatalf("state %s", p.State)
	}
	if n := f.mustNode("a.txt"); n.ID != a.ID || f.grants(a.ID) != 1 {
		t.Errorf("a.txt: id %s (was %s)", n.ID, a.ID)
	}
	if n := f.mustNode("a.txt~"); n.ID == a.ID || f.grants(n.ID) != 0 {
		t.Error("the backup took the node")
	}
	f.full() // and again: nothing left to fail
	for _, order := range [][2]string{{"d1", "d2"}, {"d2", "d1"}} {
		f.write("d1/b.txt", "v1")
		f.write("d2/keep", "k")
		f.full()
		must(t, os.Rename(f.abs("d1/b.txt"), f.abs("d2/b.txt~")))
		f.write("d1/b.txt", "v2")
		must(t, f.sc.ScanDir(f.ctx, order[0]))
		must(t, f.sc.ScanDir(f.ctx, order[1]))
		f.mustNode("d1/b.txt")
		f.mustNode("d2/b.txt~")
		must(t, os.RemoveAll(f.abs("d1")))
		must(t, os.RemoveAll(f.abs("d2")))
		f.full()
	}
}

// Apply on an index that changed since the folder was compared: a changed
// item whose node left is added, a move to a held path is skipped, a move
// whose node left its old path (Orrby moved it) leaves it and adds the item.
func TestApplyTolerant(t *testing.T) {
	f := newMountFixture(t)
	f.write("x.txt", "x")
	f.write("y.txt", "y")
	f.full()
	x, y := f.mustNode("x.txt"), f.mustNode("y.txt")
	e := func(name string) Found { return Found{Entry: Entry{Name: name, Size: 1, ModTime: time.Now()}} }
	must(t, f.idx.Apply(f.ctx, "", Diff{Changed: []Found{e("ghost.txt")}}))
	f.mustNode("ghost.txt")
	must(t, f.idx.Apply(f.ctx, "", Diff{Moved: []Move{{NodeID: x.ID, OldRel: "x.txt", NewRel: "y.txt", Entry: e("y.txt")}}}))
	if f.mustNode("x.txt").ID != x.ID || f.mustNode("y.txt").ID != y.ID {
		t.Error("a move to a held path changed the index")
	}
	must(t, f.idx.Apply(f.ctx, "", Diff{Moved: []Move{{NodeID: x.ID, OldRel: "elsewhere.txt", NewRel: "z.txt", Entry: e("z.txt")}}}))
	if f.mustNode("x.txt").ID != x.ID || f.mustNode("z.txt").ID == x.ID {
		t.Error("a move from a path the node left was applied")
	}
}
