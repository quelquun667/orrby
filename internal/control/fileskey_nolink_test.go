package control

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// noLinkDisk puts a disk without hard links (vfat, exFAT: EPERM) in place
// of os.Link, and rename as given in place of renameat2 when it is not nil.
func noLinkDisk(t *testing.T, rename func(string, string) error) {
	t.Helper()
	oldLink, oldRename := linkFile, renameNoReplace
	t.Cleanup(func() { linkFile, renameNoReplace = oldLink, oldRename })
	linkFile = func(o, n string) error { return &os.LinkError{Op: "link", Old: o, New: n, Err: syscall.EPERM} }
	if rename != nil {
		renameNoReplace = rename
	}
}

// TestDecryptWithoutHardLinks (C4 of the 1.12.0 review): on a disk that
// refuses hard links, files-key decrypt renames its finished part instead
// of throwing the work away, and never replaces a file already at <out>;
// by renameat2 where it works, else by a rename once <out> is seen absent.
// Any other failure of the link is still a failure.
func TestDecryptWithoutHardLinks(t *testing.T) {
	content := bytes.Repeat([]byte("decrypted "), 10000)
	noRenameat2 := func(o, n string) error {
		return &os.LinkError{Op: "rename", Old: o, New: n, Err: syscall.EINVAL}
	}
	for name, rename := range map[string]func(string, string) error{
		"renameat2":          nil,
		"rename after lstat": noRenameat2,
	} {
		t.Run(name, func(t *testing.T) {
			noLinkDisk(t, rename)
			dir := t.TempDir()
			out := filepath.Join(dir, "plain.out")
			if err := writeThenRename(out, bytes.NewReader(content)); err != nil {
				t.Fatalf("decrypt to a new file: %v", err)
			}
			if b, err := os.ReadFile(out); err != nil || !bytes.Equal(b, content) { //nolint:gosec // G304: the test's own file
				t.Fatalf("decrypted file: %d bytes, %v", len(b), err)
			}
			if _, err := os.Lstat(out + ".part"); !errors.Is(err, fs.ErrNotExist) {
				t.Error("the .part file was left")
			}
			// A file already at out is kept, whole.
			kept := filepath.Join(dir, "kept.out")
			if err := os.WriteFile(kept, []byte("the administrator's file"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := writeThenRename(kept, bytes.NewReader(content)); !errors.Is(err, fs.ErrExist) {
				t.Fatalf("decrypt over a file: %v, want fs.ErrExist", err)
			}
			if b, _ := os.ReadFile(kept); string(b) != "the administrator's file" { //nolint:gosec // G304: the test's own file
				t.Fatalf("the file at out was replaced: %q", b)
			}
			if _, err := os.Lstat(kept + ".part"); !errors.Is(err, fs.ErrNotExist) {
				t.Error("the .part file was left")
			}
		})
	}

	// A link that fails for another reason (the disk) is not renamed.
	oldLink := linkFile
	t.Cleanup(func() { linkFile = oldLink })
	linkFile = func(o, n string) error { return &os.LinkError{Op: "link", Old: o, New: n, Err: syscall.EIO} }
	out := filepath.Join(t.TempDir(), "io.out")
	if err := writeThenRename(out, bytes.NewReader(content)); !errors.Is(err, syscall.EIO) {
		t.Fatalf("link failing with EIO: %v", err)
	}
	if _, err := os.Lstat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("renamed after a link that failed on the disk")
	}
}
