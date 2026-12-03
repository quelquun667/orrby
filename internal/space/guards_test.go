package space

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

// openRoot refuses a root whose identity is not the accepted one (a disk
// unmounted, its empty folder left), and asks for a rescan.
func TestOpenRootChecksTheIdentity(t *testing.T) {
	f := newMountFixture(t)
	f.write("a.txt", "a")
	f.full()
	asked := 0
	f.sp.changed = func() { asked++ }
	id := f.sp.RootID()
	f.sp.accept(f.sp.RootPath(), FileID{Dev: id.Dev + 1, Ino: id.Ino})
	if _, err := f.sp.Stat(f.ctx, Ref{Path: "a.txt"}); !errors.Is(err, ErrOffline) || asked != 1 {
		t.Errorf("Stat on another root = %v, asked %d", err, asked)
	}
}

// The root swapped during a full scan for a copy (same names, another
// identity): the scan ends offline and removes nothing, even what the old
// folder lost meanwhile.
func TestScanRootSwappedDuringTheScan(t *testing.T) {
	f, _ := fiveDirs(t)
	n0 := f.count()
	cp := f.root + ".copy"
	for _, d := range []string{"d0", "d1", "d2", "d3", "d4"} {
		must(t, os.MkdirAll(cp+"/"+d, 0o750))
		must(t, os.WriteFile(cp+"/"+d+"/f.txt", []byte("x"), 0o600))
	}
	away := f.root + ".away"
	f.sc.OnDir = func(rel string) {
		if rel == "" {
			must(t, os.Rename(f.root, away))
			must(t, os.Rename(cp, f.root))
			must(t, os.Remove(away+"/d4/f.txt"))
		}
	}
	if err := f.sc.RunFull(f.ctx, false); !errors.Is(err, ErrOffline) {
		t.Fatalf("RunFull = %v, want ErrOffline", err)
	}
	if f.count() != n0 || f.node("d4/f.txt").ID == "" {
		t.Errorf("a swapped root removed items: %d (was %d)", f.count(), n0)
	}
}

// failIndex fails Children for one folder, after running hook.
type failIndex struct {
	*StoreIndex
	rel  string
	hook func()
}

func (x *failIndex) Children(ctx context.Context, rel string) ([]Indexed, error) {
	if rel == x.rel && x.hook != nil {
		x.hook()
		x.hook = nil
		return nil, errors.New("disk I/O error")
	}
	return x.StoreIndex.Children(ctx, rel)
}

// A folder that fails during a full scan makes it look at the root again:
// the root gone, the scan is offline, not in error.
func TestScanFolderErrorChecksTheRoot(t *testing.T) {
	f, _ := fiveDirs(t)
	away := f.root + ".away"
	fi := &failIndex{StoreIndex: f.idx, rel: "d2", hook: func() { must(t, os.Rename(f.root, away)) }}
	f.sc = NewScanner(f.sp, fi)
	if err := f.sc.RunFull(f.ctx, false); !errors.Is(err, ErrOffline) {
		t.Errorf("RunFull = %v, want ErrOffline", err)
	}
}

// An item missing from a folder scan, then moved by Orrby before the grace
// ended: the removal only applies while the node is still at the path the
// scan saw, so the node survives.
func TestForgetKeepsANodeOrrbyMoved(t *testing.T) {
	f := newMountFixture(t)
	f.write("a.txt", "a")
	f.write("keep.txt", "k")
	f.full()
	a := f.mustNode("a.txt")
	must(t, os.Rename(f.abs("a.txt"), f.abs("b.txt")))
	f.sc.mu.Lock()
	ix := Indexed{NodeID: a.ID, RelPath: "a.txt"}
	f.sc.pending[a.ID] = pendingGone{ix: ix, until: f.sc.now()} // seen missing at a.txt
	f.sc.mu.Unlock()
	if _, err := f.db.ExecContext(f.ctx, `UPDATE nodes SET rel_path = 'b.txt', name = 'b.txt' WHERE id = ?`, a.ID); err != nil {
		t.Fatal(err)
	}
	f.later(time.Second)
	must(t, f.sc.FlushGone(f.ctx))
	if f.mustNode("b.txt").ID != a.ID {
		t.Error("a node Orrby moved was removed")
	}
}

// findMoved cannot tell whether the old path still holds the item (its
// folder is unreadable): the item is new, the old node stays.
func TestFindMovedCannotTell(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	f := newMountFixture(t)
	f.write("locked/a.txt", "a")
	f.full()
	a := f.mustNode("locked/a.txt")
	f.grant(a.ID)
	must(t, os.Rename(f.abs("locked/a.txt"), f.abs("b.txt")))
	must(t, os.Chmod(f.abs("locked"), 0))
	t.Cleanup(func() { _ = os.Chmod(f.abs("locked"), 0o700) }) //nolint:gosec // a folder: 0700 lets t.TempDir remove it
	must(t, f.sc.ScanDir(f.ctx, ""))
	if b := f.mustNode("b.txt"); b.ID == a.ID || f.mustNode("locked/a.txt").ID != a.ID {
		t.Error("moved although the old path could not be checked")
	}
}

// An item missing, then back before the grace ended, is not removed.
func TestScanItemBackIsKept(t *testing.T) {
	f := newMountFixture(t)
	f.write("d/a.txt", "a")
	f.full()
	a := f.mustNode("d/a.txt")
	must(t, os.Rename(f.abs("d/a.txt"), f.abs("a.tmp")))
	must(t, f.sc.ScanDir(f.ctx, "d"))
	must(t, os.Rename(f.abs("a.tmp"), f.abs("d/a.txt")))
	must(t, f.sc.ScanDir(f.ctx, "d"))
	f.later(GoneGrace + time.Second)
	must(t, f.sc.FlushGone(f.ctx))
	if f.node("d/a.txt").ID != a.ID {
		t.Error("an item back in its folder was removed")
	}
}
