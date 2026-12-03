package space

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestScanIndexesWhatItShould(t *testing.T) {
	f := newMountFixture(t)
	f.write("a.txt", "aa")
	f.write("d/b.txt", "bbb")
	f.write("d/e/c.txt", "c")
	f.write(".hidden/h.txt", "h")
	f.write(".trash/b1/old.txt", "o")
	f.write("bad\xe9name.txt", "latin-1")
	f.write(".orrby-part-old", "stale")
	f.write(".orrby-part-new", "being written")
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(f.abs(".orrby-part-old"), old, old); err != nil {
		t.Fatal(err)
	}
	must(t, os.Symlink("d/b.txt", f.abs("link-in")))
	must(t, os.Symlink("/etc/passwd", f.abs("link-abs")))
	must(t, os.Symlink("../../..", f.abs("link-out")))
	must(t, os.Symlink("d", f.abs("link-dir")))
	must(t, syscall.Mkfifo(f.abs("pipe"), 0o600))
	// A folder that is the data directory under another name (a bind
	// mount): faked by giving the space that folder's identity.
	f.write("alias/secret.key", "k")
	fi, _ := os.Stat(f.abs("alias"))
	f.sp.dataID, _ = FileIDOf(fi)

	f.full()
	p := f.sc.Progress()
	for _, rel := range []string{"a.txt", "d", "d/b.txt", "d/e", "d/e/c.txt"} {
		f.mustNode(rel)
	}
	if n := f.count(); n != 5 {
		t.Errorf("indexed %d items, want 5", n)
	}
	// Every link is skipped, link-in too, though it stays in the root (#329).
	want := map[SkipReason]int64{SkipHidden: 1, SkipReserved: 3, SkipBadName: 1, SkipSymlink: 4, SkipSpecial: 1, SkipDataDir: 1}
	for k, v := range want {
		if p.Skipped[k] != v {
			t.Errorf("skipped[%s] = %d, want %d (all: %v)", k, p.Skipped[k], v, p.Skipped)
		}
	}
	if p.State != StateReady || p.Files != 3 || p.Dirs != 2 {
		t.Errorf("progress = %+v", p)
	}
	if _, err := os.Stat(f.abs(".orrby-part-old")); !os.IsNotExist(err) {
		t.Error("stale temporary file kept")
	}
	if _, err := os.Stat(f.abs(".orrby-part-new")); err != nil {
		t.Error("recent temporary file removed")
	}
	if n := f.node("link-in"); n.ID != "" {
		t.Errorf("link to a file of the root indexed (size %d)", n.Size)
	}

	// Hidden files shown on request.
	f.sp.SetFlags(false, true)
	f.full()
	f.mustNode(".hidden/h.txt")
	if f.node(".trash").ID != "" {
		t.Error(".trash indexed")
	}
	f.sp.SetFlags(false, false)
	f.full()
	if f.node(".hidden").ID != "" {
		t.Error("hidden folder kept after the switch went off")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Renames and moves made outside Orrby (mv, rsync -t, touch -d) keep the
// node's id: its access entries and links follow.
func TestScanFollowsOutsideRenames(t *testing.T) {
	f := newMountFixture(t)
	f.write("photos/2024/a.jpg", "jpeg-a")
	f.write("photos/2024/b.jpg", "jpeg-b")
	f.write("inbox/c.txt", "c")
	f.full()
	dir, a, c := f.mustNode("photos/2024"), f.mustNode("photos/2024/a.jpg"), f.mustNode("inbox/c.txt")
	f.grant(dir.ID)
	f.grant(a.ID)
	f.grant(c.ID)

	must(t, os.Rename(f.abs("photos/2024"), f.abs("photos/twenty-four"))) // mv of a folder
	must(t, os.MkdirAll(f.abs("archive"), 0o750))
	must(t, os.Rename(f.abs("inbox/c.txt"), f.abs("archive/c.txt"))) // mv to another folder
	f.full()
	if n := f.mustNode("photos/twenty-four"); n.ID != dir.ID || f.grants(n.ID) != 1 {
		t.Errorf("renamed folder: id %s (was %s), grants %d", n.ID, dir.ID, f.grants(n.ID))
	}
	if n := f.mustNode("photos/twenty-four/a.jpg"); n.ID != a.ID || f.grants(a.ID) != 1 {
		t.Errorf("file in the renamed folder: id %s (was %s)", n.ID, a.ID)
	}
	if n := f.mustNode("archive/c.txt"); n.ID != c.ID || f.grants(c.ID) != 1 {
		t.Errorf("moved file: id %s (was %s)", n.ID, c.ID)
	}
	if f.node("photos/2024").ID != "" || f.node("inbox/c.txt").ID != "" {
		t.Error("old paths still indexed")
	}

	// rsync -t / touch -d: same size, mtime set back. The ctime shows it.
	p := f.abs("archive/c.txt")
	fi, _ := os.Stat(p)
	before := f.mustNode("archive/c.txt")
	time.Sleep(10 * time.Millisecond)
	must(t, os.WriteFile(p, []byte("C"), 0o600))
	must(t, os.Chtimes(p, fi.ModTime(), fi.ModTime()))
	f.full()
	after := f.mustNode("archive/c.txt")
	if after.ID != c.ID || after.FsCtimeNs == before.FsCtimeNs {
		t.Errorf("same-size edit with the mtime set back not seen: %+v", after)
	}

	// A move seen folder by folder (the watcher), the source first: the
	// grace keeps the node until the destination is scanned.
	must(t, os.Rename(f.abs("archive/c.txt"), f.abs("photos/c.txt")))
	must(t, f.sc.ScanDir(f.ctx, "archive"))
	must(t, f.sc.ScanDir(f.ctx, "photos"))
	if n := f.mustNode("photos/c.txt"); n.ID != c.ID || f.grants(c.ID) != 1 {
		t.Errorf("move seen source first: id %s (was %s)", n.ID, c.ID)
	}

	// Where the grace lies: the destination scanned after it (a folder
	// past the inotify limit, seen at the hourly rescan). The node is gone
	// with its grants; the file comes back as a new node.
	must(t, os.Rename(f.abs("photos/c.txt"), f.abs("archive/c.txt")))
	must(t, f.sc.ScanDir(f.ctx, "photos"))
	f.later(GoneGrace + time.Second)
	must(t, f.sc.FlushGone(f.ctx))
	f.full()
	if n := f.mustNode("archive/c.txt"); n.ID == c.ID || f.grants(c.ID) != 0 {
		t.Errorf("move seen after the grace kept id %s", n.ID)
	}
}

// ext4 hands out a freed inode again at once: B, created after A was
// deleted, can get A's inode with A's size. B must not inherit A's node,
// its access entries and its links. The birth time tells them apart; without
// one, the size and mtime check does, and lies when B also got A's mtime
// (tested too). The reuse is made exact by giving A's node B's inode, as
// ext4 would have (its journal does not always hand the inode out at once).
func TestScanInodeReuse(t *testing.T) {
	for _, tc := range []struct {
		name              string
		births, sameMtime bool
		wantSame          bool
	}{
		{"birth times known, same mtime", true, true, false},
		{"no birth time, new mtime", false, false, false},
		{"no birth time, same mtime: the lie", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMountFixture(t)
			f.write("keep.txt", "k")
			f.write("a/A.txt", "same-size")
			f.full()
			a := f.mustNode("a/A.txt")
			if a.FsBtimeNs.Int64 == 0 {
				t.Skip("no birth time on this file system")
			}
			f.grant(a.ID)
			aInfo, _ := os.Stat(f.abs("a/A.txt"))
			must(t, os.Remove(f.abs("a/A.txt")))
			time.Sleep(2 * time.Millisecond) // a later mtime and birth time
			f.write("a/B.txt", "SAME-SIZE")
			if tc.sameMtime {
				must(t, os.Chtimes(f.abs("a/B.txt"), aInfo.ModTime(), aInfo.ModTime()))
			}
			f.reuse(a.ID, "a/B.txt", tc.births)
			f.full()
			b := f.mustNode("a/B.txt")
			if (b.ID == a.ID) != tc.wantSame {
				t.Fatalf("B took A's node: %v, want %v", b.ID == a.ID, tc.wantSame)
			}
			if tc.wantSame {
				return
			}
			if f.grants(b.ID) != 0 || f.node("a/A.txt").ID != "" || f.grants(a.ID) != 0 {
				t.Errorf("B inherited A (grants %d) or A still indexed", f.grants(b.ID))
			}
		})
	}
}

// A folder gone or a disk unmounted during a scan, then back (empty, then
// full): nothing is lost from the index nor from the access entries.
func TestScanRootGoneDuringScanThenBack(t *testing.T) {
	f := newMountFixture(t)
	for i := 0; i < 5; i++ {
		f.write(fmt.Sprintf("d%d/f.txt", i), "x")
	}
	f.full()
	n0 := f.count()
	file := f.mustNode("d3/f.txt")
	f.grant(file.ID)

	away := f.root + ".away"
	dirs := 0
	f.sc.OnDir = func(string) {
		if dirs++; dirs == 2 {
			must(t, os.Rename(f.root, away)) // the folder goes during the scan
		}
	}
	if err := f.sc.RunFull(f.ctx, false); !errors.Is(err, ErrOffline) {
		t.Fatalf("scan with the root gone = %v, want ErrOffline", err)
	}
	f.sc.OnDir = nil
	if p := f.sc.Progress(); p.State != StateOffline {
		t.Errorf("state = %s", p.State)
	}
	if _, err := f.sp.Stat(f.ctx, Ref{Path: "d3/f.txt"}); !errors.Is(err, ErrOffline) {
		t.Errorf("Stat while gone = %v", err)
	}
	if f.count() != n0 || f.grants(file.ID) != 1 {
		t.Fatalf("index after the root went: %d items (was %d), grants %d", f.count(), n0, f.grants(file.ID))
	}
	// Back empty (same device): suspect_empty, nothing removed.
	must(t, os.Mkdir(f.root, 0o750))
	if err := f.sc.RunFull(f.ctx, false); !errors.Is(err, ErrSuspectEmpty) {
		t.Fatalf("scan of an empty root = %v", err)
	}
	if f.count() != n0 {
		t.Fatal("suspect_empty removed items")
	}
	// Back full: everything as before.
	must(t, os.Remove(f.root))
	must(t, os.Rename(away, f.root))
	f.full()
	if f.count() != n0 || f.mustNode("d3/f.txt").ID != file.ID || f.grants(file.ID) != 1 {
		t.Error("index changed after the folder came back")
	}

	// An unmounted disk: an empty folder of another device at the path.
	// Faked by an accepted identity on another device.
	must(t, os.Rename(f.root, away))
	must(t, os.Mkdir(f.root, 0o750))
	id := f.sp.RootID()
	f.sp.accept(f.sp.RootPath(), FileID{Dev: id.Dev + 1, Ino: id.Ino})
	if err := f.sc.RunFull(f.ctx, false); !errors.Is(err, ErrOffline) {
		t.Errorf("scan of an unmounted disk = %v, want ErrOffline", err)
	}
	if f.count() != n0 {
		t.Fatal("unmounted disk removed items")
	}

	// Emptied by someone while watched: the folder scan finds every item
	// missing, but the flush sees an empty root and removes nothing.
	must(t, os.Remove(f.root))
	must(t, os.Rename(away, f.root))
	f.sp.accept(f.sp.RootPath(), FileID{})
	f.full()
	for i := 0; i < 5; i++ {
		must(t, os.RemoveAll(f.abs(fmt.Sprintf("d%d", i))))
	}
	must(t, f.sc.ScanDir(f.ctx, ""))
	f.later(GoneGrace + time.Second)
	if err := f.sc.FlushGone(f.ctx); !errors.Is(err, ErrSuspectEmpty) {
		t.Errorf("flush on an emptied root = %v", err)
	}
	if f.count() != n0 || f.grants(file.ID) != 1 {
		t.Errorf("emptied root: %d items left (was %d)", f.count(), n0)
	}
	// The admin confirms: the index empties.
	if err := f.sc.RunFull(f.ctx, true); err != nil || f.count() != 0 {
		t.Errorf("confirmed scan: %v, %d items", err, f.count())
	}
}

// A restart in the middle of a scan: the folders done are kept, the next
// scan finishes the work, and nothing is indexed twice.
func TestScanResumesAfterRestart(t *testing.T) {
	f := newMountFixture(t)
	for i := 0; i < 20; i++ {
		f.write(fmt.Sprintf("d%02d/f.txt", i), "x")
	}
	ctx, cancel := context.WithCancel(f.ctx)
	dirs := 0
	f.sc.OnDir = func(string) {
		if dirs++; dirs == 5 {
			cancel()
		}
	}
	if err := f.sc.RunFull(ctx, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("cut scan = %v", err)
	}
	partial := f.count()
	if partial == 0 || partial >= 40 {
		t.Fatalf("cut scan indexed %d items", partial)
	}
	first := f.mustNode("d00")
	f.open() // a new process
	f.full()
	if f.count() != 40 || f.mustNode("d00").ID != first.ID {
		t.Errorf("after the restart: %d items, d00 %s (was %s)", f.count(), f.mustNode("d00").ID, first.ID)
	}
}
