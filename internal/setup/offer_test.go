package setup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/quelquun667/orrby/internal/space"
)

func TestOffer(t *testing.T) {
	mounts := t.TempDir()
	data := filepath.Join(mounts, "data")
	for _, d := range []string{"data", "music", "data/files"} {
		if err := os.Mkdir(filepath.Join(mounts, d), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	// A link that names the data folder under another name (#33).
	if err := os.Symlink(data, filepath.Join(mounts, "alias")); err != nil {
		t.Fatal(err)
	}
	got, err := Offer(mounts, data)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Mount{}
	for _, m := range got {
		byName[m.Name] = m
	}
	if byName["data"].Problem != space.RootIsData || byName["music"].Problem != "" {
		t.Errorf("Offer() = %+v", got)
	}
	if _, listed := byName["alias"]; listed {
		t.Error("a link is offered as a mount")
	}
	if r := RootProblem(filepath.Join(mounts, "alias"), mounts, data); r != space.RootIsData {
		t.Errorf("RootProblem(link to the data folder) = %q, want is_data", r)
	}
	if r := RootProblem(filepath.Join(data, "files"), mounts, data); r != space.RootInsideData {
		t.Errorf("RootProblem(inside the data folder) = %q, want inside_data", r)
	}
	// Without a data folder (test servers), the mounts folder rules only.
	if r := RootProblem("/etc", mounts, ""); r != space.RootNotUnderMounts {
		t.Errorf("RootProblem(/etc, no data dir) = %q", r)
	}
	if r := RootProblem(filepath.Join(mounts, "music"), mounts, ""); r != "" {
		t.Errorf("RootProblem(music, no data dir) = %q", r)
	}
}
