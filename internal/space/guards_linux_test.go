//go:build linux

package space

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func openFixtureRoot(t *testing.T, f *mfix) (*os.Root, *os.File) {
	t.Helper()
	r, err := f.sp.openRoot()
	must(t, err)
	t.Cleanup(func() { _ = r.Close() })
	d, err := openDir(r, "")
	must(t, err)
	t.Cleanup(func() { _ = d.Close() })
	return r, d
}

// A file system with neither RENAME_NOREPLACE nor hard links (CIFS without
// unix extensions, FUSE): an error of its own, not "read-only".
func TestRenameNoReplaceWithoutFlagNorLinks(t *testing.T) {
	f := newMountFixture(t)
	f.write("a.txt", "a")
	f.write("taken.txt", "t")
	_, d := openFixtureRoot(t, f)
	noFlag := func(int, string, int, string, uint) error { return unix.EINVAL }
	for _, tc := range []struct {
		errno error
		want  error
	}{
		{unix.EPERM, ErrNoSafeRename},
		{unix.EOPNOTSUPP, ErrNoSafeRename},
		{unix.EACCES, ErrReadOnlyFS}, // the rights, not the file system
	} {
		linkat := func(int, string, int, string, int) error { return tc.errno }
		err := mapErr(renameNoReplaceWith(d, "a.txt", d, "b.txt", noFlag, linkat), true)
		if !errors.Is(err, tc.want) {
			t.Errorf("linkat %v: %v, want %v", tc.errno, err, tc.want)
		}
		if errors.Is(tc.want, ErrNoSafeRename) && errors.Is(err, ErrReadOnlyFS) {
			t.Errorf("linkat %v: still told read-only", tc.errno)
		}
	}
	// Without the flag but with hard links: renamed, never replacing.
	must(t, renameNoReplaceWith(d, "a.txt", d, "b.txt", noFlag, unix.Linkat))
	if _, err := os.Stat(f.abs("b.txt")); err != nil || exists(t, f.abs("a.txt")) {
		t.Error("fallback rename did not move the file")
	}
	if err := renameNoReplaceWith(d, "b.txt", d, "taken.txt", noFlag, unix.Linkat); !errors.Is(err, unix.EEXIST) {
		t.Errorf("fallback over an existing file = %v", err)
	}
}

// createAt never opens what is there: neither a file nor a link (a dangling
// one would otherwise create its target outside).
func TestCreateAtRefusesExistingAndLinks(t *testing.T) {
	f := newMountFixture(t)
	f.write("here.txt", "keep")
	outside := filepath.Join(t.TempDir(), "created-outside")
	must(t, os.Symlink(outside, f.abs("dangling")))
	must(t, os.Symlink("here.txt", f.abs("inside-link")))
	_, d := openFixtureRoot(t, f)
	for _, name := range []string{"here.txt", "dangling", "inside-link"} {
		if fh, err := createAt(d, name); err == nil {
			_ = fh.Close()
			t.Errorf("createAt(%s) opened it", name)
		}
	}
	if exists(t, outside) {
		t.Error("a file was created outside through a link")
	}
	if b, _ := os.ReadFile(f.abs("here.txt")); string(b) != "keep" {
		t.Error("an existing file was truncated")
	}
}

// Folders more than MaxDepth levels deep are left out and counted.
func TestReadDirMaxDepth(t *testing.T) {
	f := newMountFixture(t)
	f.write("sub/x.txt", "x")
	r, d := openFixtureRoot(t, f)
	l, err := f.sp.readDir(r, d, "", MaxDepth-1, false)
	must(t, err)
	if len(l.Entries) != 1 || l.Skipped[SkipTooDeep] != 0 {
		t.Errorf("at MaxDepth-1: %+v", l)
	}
	if _, err := d.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	l, err = f.sp.readDir(r, d, "", MaxDepth, false)
	must(t, err)
	if len(l.Entries) != 0 || l.Skipped[SkipTooDeep] != 1 {
		t.Errorf("at MaxDepth: %+v", l)
	}
}
