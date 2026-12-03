package space

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The guards added after the review of #358: an empty folder Orrby may not
// list is still removed, one purge that never goes keeps no other on the
// disk, the clean-up of a write removes only that file, a FIFO never
// blocks an open, and the two races removeAllAt guards against.

// An empty folder Orrby may not list (mode 0000) is removed, as
// os.RemoveAll removes it; a trashed folder holding one is purged for good.
func TestRemoveAllAtRemovesAnEmptyFolderItMayNotList(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root lists every folder")
	}
	locked := func(p string) {
		must(t, os.MkdirAll(p, 0o750))
		must(t, os.Chmod(p, 0))
		t.Cleanup(func() { _ = os.Chmod(p, 0o750) }) //nolint:gosec // a folder of the test
	}
	base, d := openBase(t)
	locked(filepath.Join(base, "doomed/locked"))
	if err := removeAllAt(d, "doomed"); err != nil || exists(t, filepath.Join(base, "doomed")) {
		t.Errorf("removeAllAt(doomed holding an empty folder in mode 0000) = %v, still there: %v",
			err, exists(t, filepath.Join(base, "doomed")))
	}

	f := newMountFixture(t)
	f.write("Proj/a.txt", "a")
	locked(f.abs("Proj/locked"))
	f.full()
	tok, err := f.sp.PurgeLater(f.ctx, "Proj")
	must(t, err)
	err = f.sp.FinishPurge(f.ctx, tok)
	if left := exists(t, f.abs(".trash/.purge-"+tok)); err != nil || left {
		t.Errorf("FinishPurge = %v; .trash/.purge-%s left: %v", err, tok, left)
	}
}

// A purge left aside that cannot be removed (a folder holding files that
// Orrby may not list) is logged, and the ones after it are still removed.
func TestCleanPurgesLogsAStuckItemAndGoesOn(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root lists every folder")
	}
	f := newMountFixture(t)
	// The .trash a crash leaves items in is Orrby's.
	f.orrbyTrash()
	stuck := purgePrefix + "00000000-0000-0000-0000-000000000000" // listed first
	writeFile(t, f.abs(".trash/"+stuck+"/locked/f.txt"), "f")
	must(t, os.Chmod(f.abs(".trash/"+stuck+"/locked"), 0))
	t.Cleanup(func() { _ = os.Chmod(f.abs(".trash/"+stuck+"/locked"), 0o750) }) //nolint:gosec // a folder of the test
	var goods []string
	for _, n := range []string{"1", "2", "3"} {
		g := purgePrefix + "ffffffff-0000-0000-0000-00000000000" + n
		writeFile(t, f.abs(".trash/"+g+"/a.txt"), "a")
		goods = append(goods, g)
	}
	var log bytes.Buffer
	f.sp.log = slog.New(slog.NewTextHandler(&log, nil))
	n, err := f.sp.CleanPurges(f.ctx)
	if err != nil || n != len(goods) {
		t.Errorf("CleanPurges = %d, %v; want %d, nil: the items after one that never goes are removed", n, err, len(goods))
	}
	for _, g := range goods {
		if exists(t, f.abs(".trash/"+g)) {
			t.Errorf(".trash/%s left behind a purge that never goes", g)
		}
	}
	if !exists(t, f.abs(".trash/"+stuck)) {
		t.Error("the stuck item went")
	}
	if !strings.Contains(log.String(), stuck) {
		t.Errorf("the log does not name the stuck item: %q", log.String())
	}
}

// The clean-up of a write removes the file written, and nothing put at its
// name since: not a folder with what is inside, not another file.
func TestDeleteWrittenRemovesOnlyTheFileWritten(t *testing.T) {
	f := newMountFixture(t)
	f.write("Commun/keep.txt", "k")
	f.full()
	write := func(name string) (Ref, Entry) {
		ref, e, err := f.sp.Write(f.ctx, Ref{Path: "Commun", Dir: true}, name, strings.NewReader("new"), WriteOptions{})
		must(t, err)
		return ref, e
	}

	ref, e := write("up.txt")
	must(t, os.Remove(f.abs("Commun/up.txt")))
	writeFile(t, f.abs("Commun/up.txt/precious.txt"), "theirs")
	err := f.sp.DeleteWritten(f.ctx, ref, e)
	if !exists(t, f.abs("Commun/up.txt/precious.txt")) {
		t.Errorf("DeleteWritten(%s) = %v removed a folder put at the written name", ref.Path, err)
	}
	if !errors.Is(err, ErrExists) {
		t.Errorf("DeleteWritten on a folder = %v, want ErrExists", err)
	}

	// Another file, made before the written one goes (never its inode).
	ref, e = write("up2.txt")
	writeFile(t, f.abs("Commun/theirs.tmp"), "theirs")
	must(t, os.Rename(f.abs("Commun/theirs.tmp"), f.abs("Commun/up2.txt")))
	err = f.sp.DeleteWritten(f.ctx, ref, e)
	if b, rerr := os.ReadFile(f.abs("Commun/up2.txt")); rerr != nil || string(b) != "theirs" { //nolint:gosec // a file of the test
		t.Errorf("DeleteWritten(%s) = %v removed another file put at the written name: %q, %v", ref.Path, err, b, rerr)
	}
	if !errors.Is(err, ErrExists) {
		t.Errorf("DeleteWritten on another file = %v, want ErrExists", err)
	}

	ref, e = write("up3.txt")
	must(t, f.sp.DeleteWritten(f.ctx, ref, e))
	if exists(t, f.abs("Commun/up3.txt")) {
		t.Error("DeleteWritten left the file written")
	}
	must(t, f.sp.DeleteWritten(f.ctx, ref, e)) // gone already
}

// noBlock runs fn and fails the test when it has not returned after 2 s;
// a writer opening the FIFO at fifo then frees it, so the suite never hangs.
func noBlock(t *testing.T, what, fifo string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Errorf("%s blocked 2 s on a FIFO, until a writer came", what)
		if w, err := os.OpenFile(fifo, os.O_WRONLY, 0); err == nil { //nolint:gosec // a FIFO of the test
			_ = w.Close()
		}
		<-done
	}
}

// A FIFO put where a file or a folder was indexed, or as the .from of a
// purge, never blocks: Open refuses it at once, the scan and the
// maintenance go on.
func TestFifoNeverBlocksAnOpen(t *testing.T) {
	f := newMountFixture(t)
	// The .trash a crash leaves items in is Orrby's.
	f.orrbyTrash()
	f.write("Commun/note.txt", "hello")
	f.write("Commun/sub/a.txt", "a")
	f.full()
	note := f.abs("Commun/note.txt")
	must(t, os.Remove(note))
	must(t, syscall.Mkfifo(note, 0o640))
	noBlock(t, "Open", note, func() {
		o, err := f.sp.Open(f.ctx, Ref{Path: "Commun/note.txt"})
		if err == nil {
			_ = o.Close()
		}
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("Open of a FIFO = %v, want ErrNotFound", err)
		}
	})

	sub := f.abs("Commun/sub")
	must(t, os.RemoveAll(sub))
	must(t, syscall.Mkfifo(sub, 0o640))
	noBlock(t, "ScanDir of a folder swapped for a FIFO", sub, func() { _ = f.sc.ScanDir(f.ctx, "Commun/sub") })
	noBlock(t, "ScanDir of the FIFO's folder", sub, func() {
		if err := f.sc.ScanDir(f.ctx, "Commun"); err != nil {
			t.Errorf("ScanDir(Commun) = %v", err)
		}
	})

	tok := "11111111-2222-3333-4444-555555555555"
	writeFile(t, f.abs(".trash/"+purgePrefix+tok+"/a.txt"), "a")
	from := f.abs(".trash/" + purgePrefix + tok + fromSuffix)
	must(t, syscall.Mkfifo(from, 0o600))
	noBlock(t, "CleanPurges reading a .from", from, func() {
		if _, err := f.sp.CleanPurges(f.ctx); err != nil {
			t.Errorf("CleanPurges = %v", err)
		}
	})
	if exists(t, f.abs(".trash/"+purgePrefix+tok)) {
		t.Error("the purge whose .from is a FIFO was not removed")
	}
}

// A folder swapped for a link between the unlinkat that found it and its
// open is never entered (O_NOFOLLOW): what the link names stays whole.
func TestRemoveAllAtNeverFollowsAFolderSwappedAfterTheUnlink(t *testing.T) {
	base, d := openBase(t)
	writeFile(t, filepath.Join(base, "outside/full/precious.txt"), "kept")
	writeFile(t, filepath.Join(base, "doomed/a.txt"), "a")
	swapped := false
	testHookAfterUnlink = func(_ *os.File, name string) {
		if name != "doomed" || swapped {
			return
		}
		swapped = true
		must(t, os.RemoveAll(filepath.Join(base, "doomed")))
		must(t, os.Symlink("outside/full", filepath.Join(base, "doomed")))
	}
	t.Cleanup(func() { testHookAfterUnlink = nil })
	err := removeAllAt(d, "doomed")
	if !swapped {
		t.Fatal("the hook never ran")
	}
	if !exists(t, filepath.Join(base, "outside/full/precious.txt")) {
		t.Errorf("removeAllAt(doomed) = %v went through the link the folder was swapped for: outside/full/precious.txt removed", err)
	}
}

// A pass that removes nothing (a file system that lists a name it then
// cannot find) ends emptyDir: it never loops, and the rmdir says what is
// left.
func TestEmptyDirStopsAfterAPassThatRemovesNothing(t *testing.T) {
	base, d := openBase(t)
	writeFile(t, filepath.Join(base, "d/stuck.txt"), "s")
	passes := 0
	testHookListed = func(names []string) []string {
		passes++
		if passes > 50 {
			return names // a looping emptyDir ends, the test never hangs
		}
		return []string{"ghost"} // listed, never there
	}
	t.Cleanup(func() { testHookListed = nil })
	err := removeAllAt(d, "d")
	if passes != 1 {
		t.Errorf("emptyDir read the folder %d times, want 1: a pass that removes nothing must end it", passes)
	}
	if !errors.Is(err, unix.ENOTEMPTY) {
		t.Errorf("removeAllAt = %v, want ENOTEMPTY: the rmdir says what is left", err)
	}
}
