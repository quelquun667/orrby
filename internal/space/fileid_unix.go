//go:build unix

package space

import (
	"os"
	"syscall"
)

// FileIDOf returns the device and inode of a file described by os.Stat or
// os.Lstat, and false when the platform gives none.
func FileIDOf(fi os.FileInfo) (FileID, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return FileID{}, false
	}
	return FileID{Dev: uint64(st.Dev), Ino: st.Ino}, true //nolint:unconvert // Dev is not uint64 on every unix
}
