package space

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMountedSpaceOperations(t *testing.T) {
	f := newMountFixture(t)
	ctx, m := f.ctx, f.sp
	if m.Kind() != KindMounted || !m.Supports(ReadOnlyOption) || m.Supports(Versions) {
		t.Error("features are wrong")
	}

	// Write: the file appears whole under its name, nothing else is left.
	if _, err := m.Mkdir(ctx, Ref{}, "docs"); err != nil {
		t.Fatal(err)
	}
	ref, e, err := m.Write(ctx, Ref{Path: "docs", Dir: true}, "a.txt", strings.NewReader("hello"), WriteOptions{})
	if err != nil || ref.Path != "docs/a.txt" || e.Size != 5 || e.ID == (FileID{}) || e.ChangeTime.IsZero() {
		t.Fatalf("Write = %+v, %+v, %v", ref, e, err)
	}
	if names := dirNames(t, f.abs("docs")); len(names) != 1 || names[0] != "a.txt" {
		t.Errorf("folder holds %v after Write", names)
	}
	// A taken name is never replaced.
	if _, _, err := m.Write(ctx, Ref{Path: "docs"}, "a.txt", strings.NewReader("other"), WriteOptions{}); !errors.Is(err, ErrExists) {
		t.Errorf("Write over a taken name = %v, want ErrExists", err)
	}
	if b, _ := os.ReadFile(f.abs("docs/a.txt")); string(b) != "hello" {
		t.Errorf("a.txt = %q after a refused write", b)
	}
	if names := dirNames(t, f.abs("docs")); len(names) != 1 {
		t.Errorf("a refused write left %v", names)
	}
	// Replace trashes the old one first.
	if _, _, err := m.Write(ctx, Ref{Path: "docs"}, "a.txt", strings.NewReader("v2"), WriteOptions{Replace: true, TrashBatch: "b1"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f.abs(".trash/b1/a.txt")); string(b) != "hello" {
		t.Errorf("replaced file in the trash = %q", b)
	}
	if fi, err := os.Stat(f.abs(".trash")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf(".trash = %v, %v; want mode 0700", fi, err)
	}

	// Open with Range.
	obj, err := m.Open(ctx, Ref{Path: "docs/a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := obj.Seek(1, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(obj); err != nil || string(b) != "2" {
		t.Errorf("read from 1 = %q, %v", b, err)
	}
	_ = obj.Close()

	// Rename, Move, no replace.
	f.write("docs/b.txt", "b")
	if _, err := m.Rename(ctx, Ref{Path: "docs/b.txt"}, "a.txt"); !errors.Is(err, ErrExists) {
		t.Errorf("Rename onto a taken name = %v", err)
	}
	if r, err := m.Rename(ctx, Ref{Path: "docs/b.txt"}, "c.txt"); err != nil || r.Path != "docs/c.txt" {
		t.Errorf("Rename = %+v, %v", r, err)
	}
	if r, err := m.Move(ctx, Ref{Path: "docs/c.txt"}, Ref{}, "c.txt"); err != nil || r.Path != "c.txt" {
		t.Errorf("Move = %+v, %v", r, err)
	}
	if _, err := m.Move(ctx, Ref{Path: "docs", Dir: true}, Ref{Path: "docs"}, "x"); !errors.Is(err, ErrBadPath) {
		t.Errorf("Move a folder into itself = %v", err)
	}

	// Trash, Restore, Delete.
	tr, err := m.Trash(ctx, Ref{Path: "docs", Dir: true}, "b2")
	if err != nil || tr.Path != ".trash/b2/docs" {
		t.Fatalf("Trash = %+v, %v", tr, err)
	}
	if _, err := m.Restore(ctx, Ref{Path: ".trash/b2/docs/a.txt"}, Ref{}, "a.txt"); err != nil {
		t.Errorf("Restore of an item below a trashed folder: %v", err)
	}
	if _, err := m.Restore(ctx, tr, Ref{}, "docs"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.abs(".trash/b2")); !os.IsNotExist(err) {
		t.Errorf("empty batch folder left: %v", err)
	}
	if err := m.Delete(ctx, Ref{Path: ".trash/b1/a.txt"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, Ref{Path: "docs", Dir: true}); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, Ref{Path: "docs", Dir: true}); err != nil {
		t.Errorf("Delete of what is gone = %v", err)
	}
	if _, err := m.Stat(ctx, Ref{Path: "docs"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stat after Delete = %v", err)
	}
	if err := m.Delete(ctx, Ref{}); !errors.Is(err, ErrBadPath) {
		t.Errorf("Delete of the root = %v", err)
	}

	// Names Orrby keeps for itself, and paths that leave.
	for _, bad := range []string{"../x", "/etc", ".trash/b1/a.txt/../../..", ".orrby-part-x"} {
		if _, err := m.Stat(ctx, Ref{Path: bad}); err == nil {
			t.Errorf("Stat(%q) accepted", bad)
		}
	}
	if _, err := m.Mkdir(ctx, Ref{}, ".trash"); !errors.Is(err, ErrReserved) {
		t.Errorf("Mkdir .trash = %v", err)
	}

	// The read-only flag refuses every write.
	m.SetFlags(true, false)
	if _, _, err := m.Write(ctx, Ref{}, "z", strings.NewReader("z"), WriteOptions{}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("Write in a read-only space = %v", err)
	}
	if err := m.Delete(ctx, Ref{Path: "c.txt"}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("Delete in a read-only space = %v", err)
	}
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

// A folder swapped for a link that leaves the root after the space was
// opened (issue #33): every operation through it is refused and nothing is
// written outside.
func TestMountedSpaceLinkSwappedIn(t *testing.T) {
	f := newMountFixture(t)
	ctx, m := f.ctx, f.sp
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.write("sub/x.txt", "x")
	f.full()
	// The race: between the index and the use, sub becomes a link.
	if err := os.RemoveAll(f.abs("sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, f.abs("sub")); err != nil {
		t.Fatal(err)
	}
	dir := Ref{Path: "sub", Dir: true}
	if _, _, err := m.Write(ctx, dir, "evil", strings.NewReader("e"), WriteOptions{}); err == nil {
		t.Error("Write through the link accepted")
	}
	if _, err := m.Mkdir(ctx, dir, "evil"); err == nil {
		t.Error("Mkdir through the link accepted")
	}
	if _, err := m.Open(ctx, Ref{Path: "sub/secret"}); err == nil {
		t.Error("Open through the link accepted")
	}
	if _, err := m.Trash(ctx, Ref{Path: "sub/secret"}, "b"); err == nil {
		t.Error("Trash through the link accepted")
	}
	if err := m.Delete(ctx, Ref{Path: "sub/secret"}); err != nil {
		t.Logf("Delete through the link: %v", err)
	}
	if _, err := m.List(ctx, dir); err == nil {
		t.Error("List through the link accepted")
	}
	if names := dirNames(t, outside); len(names) != 1 || names[0] != "secret" {
		t.Errorf("outside folder holds %v", names)
	}
	// The scan does not follow it either: sub is now a link to a folder.
	f.full()
	if f.node("sub").ID != "" || f.sc.Progress().Skipped[SkipSymlink] != 1 {
		t.Errorf("scan after the swap: node %v, skipped %v", f.node("sub").ID, f.sc.Progress().Skipped)
	}
	// .trash swapped for a link: trashing is refused.
	if err := os.Symlink(outside, f.abs(".trash")); err != nil {
		t.Fatal(err)
	}
	f.write("y.txt", "y")
	if _, err := m.Trash(ctx, Ref{Path: "y.txt"}, "b"); err == nil {
		t.Error("Trash into a .trash link accepted")
	}
	if names := dirNames(t, outside); len(names) != 1 {
		t.Errorf("outside folder holds %v", names)
	}
}

// A file rewritten by another program while Orrby reads it: the read stops
// with ErrChanged instead of mixing two versions, also when the other
// program keeps the size and sets the mtime back.
func TestMountedOpenChangedWhileRead(t *testing.T) {
	f := newMountFixture(t)
	big := bytes.Repeat([]byte("a"), 1<<20)
	f.write("f.bin", string(big))
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, p string, fi os.FileInfo)
	}{
		{"appended", func(t *testing.T, p string, _ os.FileInfo) {
			fh, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0) //nolint:gosec // a test file
			if err != nil {
				t.Fatal(err)
			}
			_, _ = fh.WriteString("more")
			_ = fh.Close()
		}},
		{"same size, mtime set back", func(t *testing.T, p string, fi os.FileInfo) {
			fh, err := os.OpenFile(p, os.O_WRONLY, 0) //nolint:gosec // a test file
			if err != nil {
				t.Fatal(err)
			}
			_, _ = fh.WriteAt([]byte("b"), 1<<19)
			_ = fh.Close()
			if err := os.Chtimes(p, fi.ModTime(), fi.ModTime()); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fi, _ := os.Stat(f.abs("f.bin"))
			obj, err := f.sp.Open(f.ctx, Ref{Path: "f.bin"})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = obj.Close() }()
			buf := make([]byte, 4096)
			if _, err := obj.Read(buf); err != nil {
				t.Fatal(err)
			}
			time.Sleep(10 * time.Millisecond) // a ctime tick
			tc.change(t, f.abs("f.bin"), fi)
			if _, err := io.ReadAll(obj); !errors.Is(err, ErrChanged) {
				t.Errorf("read after the change = %v, want ErrChanged", err)
			}
		})
	}
}

// A folder the server may not write to (a read-only file system or plain
// permissions) gives ErrReadOnlyFS, and nothing is left behind.
func TestMountedReadOnlyFS(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes everywhere")
	}
	f := newMountFixture(t)
	f.write("ro/keep.txt", "k")
	if err := os.Chmod(f.abs("ro"), 0o555); err != nil { //nolint:gosec // a folder without write access
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.abs("ro"), 0o750) }) //nolint:gosec // back to normal
	dir := Ref{Path: "ro", Dir: true}
	if _, _, err := f.sp.Write(f.ctx, dir, "n.txt", strings.NewReader("n"), WriteOptions{}); !errors.Is(err, ErrReadOnlyFS) {
		t.Errorf("Write = %v, want ErrReadOnlyFS", err)
	}
	if _, err := f.sp.Mkdir(f.ctx, dir, "d"); !errors.Is(err, ErrReadOnlyFS) {
		t.Errorf("Mkdir = %v, want ErrReadOnlyFS", err)
	}
	if _, err := f.sp.Trash(f.ctx, Ref{Path: "ro/keep.txt"}, "b"); !errors.Is(err, ErrReadOnlyFS) {
		t.Errorf("Trash = %v, want ErrReadOnlyFS", err)
	}
	if names := dirNames(t, f.abs("ro")); len(names) != 1 {
		t.Errorf("ro holds %v", names)
	}
	// EROFS (a file system mounted ro) is mapped the same way.
	if err := mapErr(&os.PathError{Op: "openat", Path: "x", Err: syscall.EROFS}, true); !errors.Is(err, ErrReadOnlyFS) {
		t.Errorf("mapErr(EROFS) = %v", err)
	}
	if err := mapErr(&os.PathError{Op: "openat", Path: "x", Err: syscall.EACCES}, false); errors.Is(err, ErrReadOnlyFS) {
		t.Error("EACCES on a read became ErrReadOnlyFS")
	}
	p := ProbeMount(f.ctx, f.cfg())
	if !p.Readable || !p.WriteTried || !p.Writable || p.FSType == "" || p.Root != "" {
		t.Errorf("ProbeMount = %+v", p)
	}
}

// A write stalled for more than a day (or whose temporary file got an old
// mtime: a clock set back) keeps its temporary file: this process knows it
// is still writing it. The rule that replaced "the mtime decides" (the lie
// this test pinned before: the rescan removed it and the write failed).
// Where the new rule lies: a second Orrby on the same folder (two
// containers mounting one disk) does not know the first one's writes, and
// still trusts the mtime for them.
func TestMountedTempInProgressKept(t *testing.T) {
	f := newMountFixture(t)
	f.full()
	f.write(".orrby-part-crashed", "left by a crash")
	old := time.Now().Add(-48 * time.Hour)
	must(t, os.Chtimes(f.abs(".orrby-part-crashed"), old, old))
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		_, _, err := f.sp.Write(f.ctx, Ref{}, "slow.bin", pr, WriteOptions{})
		done <- err
	}()
	_, _ = pw.Write([]byte("part"))
	var tmp string
	for i := 0; i < 100 && tmp == ""; i++ {
		for _, n := range dirNames(t, f.root) {
			if strings.HasPrefix(n, tempPart) && n != ".orrby-part-crashed" {
				tmp = n
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if tmp == "" {
		t.Fatal("no temporary file while writing")
	}
	must(t, os.Chtimes(f.abs(tmp), old, old))
	if err := f.sc.ScanDir(f.ctx, ""); err != nil {
		t.Fatal(err)
	}
	_, _ = pw.Write([]byte("rest"))
	_ = pw.Close()
	if err := <-done; err != nil {
		t.Errorf("Write failed: %v (its temporary file was removed)", err)
	}
	if b, err := os.ReadFile(f.abs("slow.bin")); err != nil || string(b) != "partrest" {
		t.Errorf("slow.bin = %q, %v", b, err)
	}
	if names := dirNames(t, f.root); len(names) != 1 {
		t.Errorf("root holds %v, want only slow.bin (the crashed write's file removed)", names)
	}
}
