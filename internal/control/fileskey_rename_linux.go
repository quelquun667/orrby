//go:build linux

package control

import (
	"os"

	"golang.org/x/sys/unix"
)

// renameNoReplaceOS renames oldpath to newpath, failing with EEXIST when
// newpath exists, in one step (renameat2 RENAME_NOREPLACE).
func renameNoReplaceOS(oldpath, newpath string) error {
	if err := unix.Renameat2(unix.AT_FDCWD, oldpath, unix.AT_FDCWD, newpath, unix.RENAME_NOREPLACE); err != nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
	}
	return nil
}
