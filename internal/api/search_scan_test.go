package api

import (
	"slices"
	"testing"
)

// A 2-character scan is kept for the next page and the next keystroke, and
// forgotten as soon as a name changes: a new, a renamed and a trashed name
// show at once.
func TestSearchScanCacheFollowsChanges(t *testing.T) {
	t.Parallel()
	f := searchWorld(t)
	before := placedNames(f.search(f.alexC, "ec").Files)
	if n := len(f.srv.searchScans.entries); n != 1 {
		t.Fatalf("%d scans kept, want 1", n)
	}
	if again := placedNames(f.search(f.alexC, "ec").Files); !slices.Equal(again, before) {
		t.Errorf("a cached answer differs: %q, then %q", before, again)
	}
	f.addNode("c-new", f.alexSpace, "", "ec nouveau", false)
	if got := placedNames(f.search(f.alexC, "ec").Files); !slices.Contains(got, "ec nouveau") {
		t.Errorf("a new name is not found: %q", got)
	}
	f.exec(`UPDATE nodes SET name = 'zzz' WHERE id = 'c-new'`)
	if got := placedNames(f.search(f.alexC, "ec").Files); slices.Contains(got, "ec nouveau") {
		t.Errorf("a renamed name is still found: %q", got)
	}
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'f-exact'`)
	if got := placedNames(f.search(f.alexC, "ec").Files); slices.Contains(got, "ECOLE") {
		t.Errorf("a trashed name is still found: %q", got)
	}
}
