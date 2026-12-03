//go:build linux

package space

import (
	"os"
	"path/filepath"
	"testing"
)

// The root opened without following links: a link anywhere on the way is
// refused, by openat2 and by the openat chain.
func TestOpenDirNoFollow(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real", "root")
	must(t, os.MkdirAll(real, 0o750))
	must(t, os.Symlink(filepath.Join(base, "real"), filepath.Join(base, "link")))
	for name, open := range map[string]func(string) (*os.File, error){"openat2": openDirNoFollow, "chain": openDirChain} {
		d, err := open(real)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_ = d.Close()
		if d, err := open(filepath.Join(base, "link", "root")); err == nil {
			_ = d.Close()
			t.Errorf("%s: a link on the way was followed", name)
		}
		if d, err := open(filepath.Join(base, "link")); err == nil {
			_ = d.Close()
			t.Errorf("%s: a final link was followed", name)
		}
	}
	if d, err := openDirChain("/"); err != nil {
		t.Errorf("chain on /: %v", err)
	} else {
		_ = d.Close()
	}
}
