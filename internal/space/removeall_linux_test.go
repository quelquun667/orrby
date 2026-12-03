package space

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// The tests of removeAllAt (#329), the remove of Delete and of the purge in
// a mounted space: it never goes through a link, never leaves the folder it
// was given, stops cleanly on an error, and copes with deep folders and odd
// names.

// openBase makes a temporary folder and opens it the way a mounted space
// opens its folders.
func openBase(t *testing.T) (string, *os.File) {
	t.Helper()
	base := t.TempDir()
	d, err := os.Open(base) //nolint:gosec // a folder of the test
	must(t, err)
	t.Cleanup(func() { _ = d.Close() })
	return base, d
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(p), 0o750))
	must(t, os.WriteFile(p, []byte(content), 0o600))
}

// The links in the folder removed, to a folder and to a file outside it, are
// removed themselves; what they name stays. A link given as the name is
// removed, never what it names.
func TestRemoveAllAtNeverEntersALink(t *testing.T) {
	base, d := openBase(t)
	writeFile(t, filepath.Join(base, "outside/f.txt"), "kept")
	writeFile(t, filepath.Join(base, "outside/inner/g.txt"), "kept")
	writeFile(t, filepath.Join(base, "doomed/a.txt"), "a")
	must(t, os.Symlink("../outside", filepath.Join(base, "doomed/dirlink")))
	writeFile(t, filepath.Join(base, "doomed/sub/b.txt"), "b")
	must(t, os.Symlink("../../outside/f.txt", filepath.Join(base, "doomed/sub/filelink")))
	must(t, os.Symlink(filepath.Join(base, "outside"), filepath.Join(base, "doomed/sub/abslink")))
	must(t, os.Symlink("outside", filepath.Join(base, "toplink")))

	must(t, removeAllAt(d, "doomed"))
	must(t, removeAllAt(d, "toplink"))
	for _, rel := range []string{"doomed", "toplink"} {
		if _, err := os.Lstat(filepath.Join(base, rel)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s still there: %v", rel, err)
		}
	}
	for _, rel := range []string{"outside/f.txt", "outside/inner/g.txt"} {
		if b, err := os.ReadFile(filepath.Join(base, rel)); err != nil || string(b) != "kept" { //nolint:gosec // a file of the test
			t.Errorf("%s, named by a link, after the remove: %q, %v", rel, b, err)
		}
	}
}

// A name that is not one name of the folder is refused before anything is
// removed: removeAllAt never works above or beside the folder it was given.
func TestRemoveAllAtStaysInItsFolder(t *testing.T) {
	parent := t.TempDir()
	writeFile(t, filepath.Join(parent, "outside/f.txt"), "kept")
	writeFile(t, filepath.Join(parent, "base/a/b.txt"), "kept")
	d, err := os.Open(filepath.Join(parent, "base")) //nolint:gosec // a folder of the test
	must(t, err)
	defer func() { _ = d.Close() }()
	for _, name := range []string{"", ".", "..", "../outside", "a/b.txt", "a/", "/"} {
		if err := removeAllAt(d, name); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("removeAllAt(%q) = %v, want fs.ErrInvalid", name, err)
		}
	}
	for _, rel := range []string{"outside/f.txt", "base/a/b.txt"} {
		if !exists(t, filepath.Join(parent, rel)) {
			t.Errorf("%s removed", rel)
		}
	}
}

// An error in the middle (a folder whose content may not be removed) stops
// the remove with that error; what is outside the target is never touched
// and the folder in error keeps its content.
func TestRemoveAllAtStopsOnError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes from a read-only folder")
	}
	base, d := openBase(t)
	writeFile(t, filepath.Join(base, "keep.txt"), "kept")
	writeFile(t, filepath.Join(base, "doomed/a/locked/f.txt"), "f")
	writeFile(t, filepath.Join(base, "doomed/z.txt"), "z")
	locked := filepath.Join(base, "doomed/a/locked")
	must(t, os.Chmod(locked, 0o500))                  //nolint:gosec // read-only on purpose
	t.Cleanup(func() { _ = os.Chmod(locked, 0o750) }) //nolint:gosec // put back for TempDir

	err := removeAllAt(d, "doomed")
	if !errors.Is(err, unix.EACCES) {
		t.Fatalf("removeAllAt = %v, want EACCES", err)
	}
	for _, rel := range []string{"keep.txt", "doomed/a/locked/f.txt"} {
		if !exists(t, filepath.Join(base, rel)) {
			t.Errorf("%s removed", rel)
		}
	}
}

// A folder much deeper than PATH_MAX allows to name (and than MaxDepth) is
// removed whole: each level is reached through its parent's descriptor.
func TestRemoveAllAtDeepFolder(t *testing.T) {
	base, d := openBase(t)
	const depth = 1500        // "deep/" * 1500 = 7500 bytes, past PATH_MAX (4096)
	cur, err := os.Open(base) //nolint:gosec // a folder of the test
	must(t, err)
	for i := range depth {
		must(t, unix.Mkdirat(int(cur.Fd()), "deep", 0o750))
		if i == depth-1 {
			fd, err := unix.Openat(int(cur.Fd()), "deep/f.txt", unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
			must(t, err)
			_ = unix.Close(fd)
		}
		next, err := openDirAt(cur, "deep")
		_ = cur.Close()
		must(t, err)
		cur = next
	}
	_ = cur.Close()
	must(t, removeAllAt(d, "deep"))
	if exists(t, filepath.Join(base, "deep")) {
		t.Error("deep folder still there")
	}
}

// Odd names (a line break, a leading dash, bytes that are not UTF-8, 255
// bytes, a backslash, spaces) are removed like any other, also across
// several batches of the folder reading.
func TestRemoveAllAtOddNames(t *testing.T) {
	was := readDirBatch
	readDirBatch = 2
	defer func() { readDirBatch = was }()
	base, d := openBase(t)
	names := []string{"a\nb", "-rf", "\xff\xfe", strings.Repeat("x", 255), `back\slash`, " lead", "trail ", "*", "a\tb"}
	for _, n := range names {
		writeFile(t, filepath.Join(base, "doomed", n), "x")
		writeFile(t, filepath.Join(base, "doomed", "dir "+n[:min(len(n), 200)], "in.txt"), "x")
	}
	writeFile(t, filepath.Join(base, "keep.txt"), "kept")
	must(t, removeAllAt(d, "doomed"))
	if exists(t, filepath.Join(base, "doomed")) {
		t.Error("doomed still there")
	}
	writeFile(t, filepath.Join(base, "\xff\nodd"), "x")
	must(t, removeAllAt(d, "\xff\nodd"))
	if exists(t, filepath.Join(base, "\xff\nodd")) || !exists(t, filepath.Join(base, "keep.txt")) {
		t.Error("odd top name not removed alone")
	}
}
