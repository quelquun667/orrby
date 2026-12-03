// Package setup holds the first-run wizard's rules that do not depend on HTTP:
// which existing folders can become mounted spaces.
package setup

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/quelquun667/orrby/internal/space"
)

// Mount is an existing folder the wizard offers to mount as a space.
type Mount struct {
	Path string `json:"path"`
	Name string `json:"name"`
	// Problem is why it cannot be mounted (Offer), "" if it can.
	Problem space.RootReason `json:"problem,omitempty"`
	// ReadOnlyFS: its file system is mounted read-only (Offer).
	ReadOnlyFS bool `json:"readOnlyFs"`
}

// ErrBadMount is returned for a path that is not a folder directly under the
// mounts directory.
var ErrBadMount = errors.New("setup: not a folder directly under the mounts directory")

// ListMounts returns the folders directly under dir, sorted by name. Hidden
// folders and symbolic links are left out. A missing dir has no mounts.
func ListMounts(dir string) ([]Mount, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return []Mount{}, nil
	}
	if err != nil {
		return nil, err
	}
	mounts := []Mount{}
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			mounts = append(mounts, Mount{Path: filepath.Join(dir, e.Name()), Name: e.Name()})
		}
	}
	return mounts, nil
}

// CheckMount checks that path is one of the folders ListMounts(dir) offers:
// an absolute, clean path whose parent is dir, naming a real directory (not a
// symbolic link, which could lead outside dir). It returns the folder's name.
func CheckMount(dir, path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path ||
		filepath.Dir(path) != filepath.Clean(dir) {
		return "", ErrBadMount
	}
	name := filepath.Base(path)
	if name == "" || name == "." || name == ".." || name == string(filepath.Separator) ||
		strings.HasPrefix(name, ".") {
		return "", ErrBadMount
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return "", ErrBadMount
	}
	return name, nil
}
