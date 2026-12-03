//go:build !linux

package space

import (
	"os"
	"path/filepath"
)

// openDirNoFollow refuses a link at the last component only, outside Linux.
func openDirNoFollow(abs string) (*os.File, error) {
	fi, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, &os.PathError{Op: "open", Path: abs, Err: os.ErrNotExist}
	}
	return os.Open(abs) //nolint:gosec // the resolved root
}

func hasName(dir *os.File, name string) bool {
	_, err := os.Lstat(filepath.Join(dir.Name(), name))
	return err == nil
}
