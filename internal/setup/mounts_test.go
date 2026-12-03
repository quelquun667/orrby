package setup

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// newMountsDir makes dir/{movies,music,.hidden}, a file and a symlink to a
// folder outside dir.
func newMountsDir(t *testing.T) (dir, outside string) {
	t.Helper()
	root := t.TempDir()
	dir = filepath.Join(root, "mnt")
	outside = filepath.Join(root, "outside")
	for _, d := range []string{"music", "movies", ".hidden"} {
		if err := os.MkdirAll(filepath.Join(dir, d, "sub"), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(outside, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	return dir, outside
}

func TestListMounts(t *testing.T) {
	dir, _ := newMountsDir(t)
	got, err := ListMounts(dir)
	if err != nil {
		t.Fatalf("ListMounts() error = %v", err)
	}
	want := []Mount{
		{Path: filepath.Join(dir, "movies"), Name: "movies"},
		{Path: filepath.Join(dir, "music"), Name: "music"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ListMounts() = %v, want %v", got, want)
	}

	got, err = ListMounts(filepath.Join(dir, "missing"))
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("ListMounts(missing) = %v, %v; want an empty list", got, err)
	}
}

func TestCheckMount(t *testing.T) {
	dir, outside := newMountsDir(t)
	if name, err := CheckMount(dir, filepath.Join(dir, "music")); err != nil || name != "music" {
		t.Errorf("CheckMount(music) = %q, %v; want music", name, err)
	}
	if name, err := CheckMount(dir+"/", filepath.Join(dir, "movies")); err != nil || name != "movies" {
		t.Errorf("CheckMount with a trailing slash on dir = %q, %v; want movies", name, err)
	}
	for _, p := range []string{
		"",
		"music",
		dir,
		dir + "/",
		dir + "/music/",
		dir + "/./music",
		dir + "/music/../music",
		dir + "/../outside",
		dir + "/music/sub",
		dir + "/.hidden",
		dir + "/..",
		dir + "/escape",
		dir + "/notes.txt",
		dir + "/missing",
		outside,
		"/",
	} {
		if _, err := CheckMount(dir, p); err == nil {
			t.Errorf("CheckMount(%q) accepted", p)
		}
	}
}
