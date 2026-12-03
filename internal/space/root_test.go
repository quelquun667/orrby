package space

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// fiveDirs indexes d0..d4/f.txt and grants d3/f.txt.
func fiveDirs(t *testing.T) (*mfix, string) {
	t.Helper()
	f := newMountFixture(t)
	for i := 0; i < 5; i++ {
		f.write(fmt.Sprintf("d%d/f.txt", i), "x")
	}
	f.full()
	file := f.mustNode("d3/f.txt")
	f.grant(file.ID)
	return f, file.ID
}

// swapRoot moves the indexed root away and puts a new folder holding the
// first n of d0..d4 (empty) and a folder of its own.
func swapRoot(t *testing.T, f *mfix, n int) string {
	t.Helper()
	away := f.root + fmt.Sprintf(".away%d", n)
	must(t, os.Rename(f.root, away))
	must(t, os.Mkdir(f.root, 0o750))
	for i := 0; i < n; i++ {
		must(t, os.Mkdir(f.abs(fmt.Sprintf("d%d", i)), 0o750))
	}
	f.write("app/new.txt", "written in the empty mount point")
	return away
}

func putBack(t *testing.T, f *mfix, away string) {
	t.Helper()
	must(t, os.RemoveAll(f.root))
	must(t, os.Rename(away, f.root))
}

// A disk unmounted, then something written in the empty folder left: the
// root has another identity and few of the indexed names. suspect_empty
// ("replaced"), nothing removed; the indexed folder back, all is as before.
// The threshold (KeptShare, half the names): 2 of 5 is replaced, 3 of 5 is
// the same folder, and that is where it lies (3 empty folders of the same
// names take the place of the indexed ones, their files are removed).
func TestScanRootReplaced(t *testing.T) {
	f, fileID := fiveDirs(t)
	n0 := f.count()
	for _, kept := range []int{0, 2} {
		away := swapRoot(t, f, kept)
		if err := f.sc.RunFull(f.ctx, false); !errors.Is(err, ErrRootReplaced) || !errors.Is(err, ErrSuspectEmpty) {
			t.Fatalf("%d names kept: RunFull = %v, want ErrRootReplaced", kept, err)
		}
		if p := f.sc.Progress(); p.State != StateSuspectEmpty || p.Error != "replaced" {
			t.Errorf("state %s %q", p.State, p.Error)
		}
		if f.count() != n0 || f.grants(fileID) != 1 {
			t.Fatalf("a replaced root removed items: %d (was %d)", f.count(), n0)
		}
		if err := f.sc.FlushGone(f.ctx); err != nil && !errors.Is(err, ErrSuspectEmpty) {
			t.Errorf("flush: %v", err)
		}
		putBack(t, f, away)
		f.full()
		if f.count() != n0 || f.mustNode("d3/f.txt").ID != fileID {
			t.Fatal("index changed once the folder was back")
		}
	}
	// 3 of 5: taken as the same folder (the lie: the files go).
	away := swapRoot(t, f, 3)
	f.full()
	if f.node("d0/f.txt").ID != "" || f.mustNode("app/new.txt").ID == "" {
		t.Error("3 of 5 names: not taken as the same folder")
	}
	putBack(t, f, away)
	f.full()
	// An admin confirms a replaced root: taken as is.
	away = swapRoot(t, f, 0)
	if err := f.sc.RunFull(f.ctx, true); err != nil || f.node("d3/f.txt").ID != "" {
		t.Errorf("confirmed: %v", err)
	}
	must(t, os.RemoveAll(away))
}

// A network share mounted again: a new device number, the same root inode,
// files in it. It is the same folder; nothing is lost.
func TestScanRootNewDeviceSameInode(t *testing.T) {
	f, fileID := fiveDirs(t)
	id := f.sp.RootID()
	must(t, os.Remove(f.abs("d0/f.txt")))
	must(t, os.Remove(f.abs("d0")))
	must(t, os.Remove(f.abs("d1/f.txt")))
	must(t, os.Remove(f.abs("d1")))
	must(t, os.Remove(f.abs("d2/f.txt")))
	must(t, os.Remove(f.abs("d2"))) // 2 of 5 names left: only the inode says it is the same
	f.sp.accept(f.sp.RootPath(), FileID{Dev: id.Dev + 1, Ino: id.Ino})
	f.full()
	if f.mustNode("d3/f.txt").ID != fileID || f.grants(fileID) != 1 {
		t.Error("remounted share lost its nodes")
	}
}

// A disk mounted below the root, unmounted: its folder is an empty folder
// of the parent's device. Its subtree stays indexed with its access
// entries, listed in Progress.Offline; back, it is scanned again.
func TestScanDiskUnmountedBelowTheRoot(t *testing.T) {
	f := newMountFixture(t)
	f.write("usb/a.txt", "a")
	f.write("usb/b/c.txt", "c")
	f.write("empty/.keep", "")
	f.full()
	usb, a := f.mustNode("usb"), f.mustNode("usb/a.txt")
	f.grant(a.ID)
	// It was another device when indexed.
	if _, err := f.db.ExecContext(f.ctx, `UPDATE nodes SET fs_dev = fs_dev + 1 WHERE id = ?`, usb.ID); err != nil {
		t.Fatal(err)
	}
	away := filepath.Join(t.TempDir(), "usb")
	must(t, os.Rename(f.abs("usb"), away))
	must(t, os.Mkdir(f.abs("usb"), 0o750))
	f.full()
	if p := f.sc.Progress(); len(p.Offline) != 1 || p.Offline[0] != "usb" {
		t.Errorf("Offline = %v", p.Offline)
	}
	must(t, f.sc.ScanDir(f.ctx, ""))
	f.later(GoneGrace * 2)
	must(t, f.sc.FlushGone(f.ctx))
	if f.mustNode("usb/a.txt").ID != a.ID || f.grants(a.ID) != 1 || f.node("usb/b/c.txt").ID == "" {
		t.Fatal("the unmounted disk's subtree was touched")
	}
	// Back (here: the same folder put back; its device is this one now).
	must(t, os.Remove(f.abs("usb")))
	must(t, os.Rename(away, f.abs("usb")))
	f.full()
	if p := f.sc.Progress(); len(p.Offline) != 0 || f.mustNode("usb/a.txt").ID != a.ID {
		t.Errorf("back: Offline %v", p.Offline)
	}
	// Where it lies: a folder emptied by someone while it was another
	// device stays as indexed; tested by the case above (empty, other
	// device when indexed), it is the same view.
}

// The root of another mounted space found inside this one (a bind mount)
// is skipped, by identity.
func TestScanSkipsOtherSpacesRoots(t *testing.T) {
	f := newMountFixture(t)
	f.write("other/x.txt", "x")
	f.write("mine.txt", "m")
	fi, _ := os.Stat(f.abs("other"))
	other, _ := FileIDOf(fi)
	f.sc.OtherRoots = func() []FileID { return []FileID{other} }
	f.full()
	if f.node("other").ID != "" || f.node("other/x.txt").ID != "" || f.node("mine.txt").ID == "" {
		t.Error("another space's root was indexed")
	}
	if p := f.sc.Progress(); p.Skipped[SkipOtherSpace] != 1 {
		t.Errorf("skipped %v", p.Skipped)
	}
}

// After ScanDir, the folder's own dates are the disk's: a listing that
// compares them does not scan it again.
func TestScanDirRecordsTheFolderDates(t *testing.T) {
	f := newMountFixture(t)
	f.write("d/a.txt", "a")
	f.full()
	f.write("d/b.txt", "b")
	must(t, f.sc.ScanDir(f.ctx, "d"))
	fi, _ := os.Stat(f.abs("d"))
	if n := f.mustNode("d"); n.FsMtimeNs.Int64 != fi.ModTime().UnixNano() || n.FsCtimeNs.Int64 != changeTime(fi).UnixNano() {
		t.Errorf("folder dates not recorded: %d, want %d", n.FsMtimeNs.Int64, fi.ModTime().UnixNano())
	}
}
