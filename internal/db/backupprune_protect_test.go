package db

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Every copy given to protect is kept, not only the first: the two oldest,
// given by full path and by name, stay with the newest two; an empty one is
// ignored.
func TestPruneBeforeProtectsEveryGivenCopy(t *testing.T) {
	dir := t.TempDir()
	var names []string
	for d := 1; d <= 6; d++ {
		n := fmt.Sprintf("orrby-before-addons-202601%02dT000000Z.db", d)
		names = append(names, n)
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := PruneBefore(dir, "addons", 2, "", filepath.Join(dir, names[0]), names[1]); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if want := []string{names[0], names[1], names[4], names[5]}; !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
}
