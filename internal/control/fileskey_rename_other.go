//go:build !linux

package control

import (
	"errors"
	"os"
)

// renameNoReplaceOS has no single-step form here: publishPart falls back
// to a rename once newpath is seen absent.
func renameNoReplaceOS(oldpath, newpath string) error {
	return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: errors.ErrUnsupported}
}
