package addontest_test

import (
	"fmt"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
)

// The fake's Nodes.Files pages as the Host does: live files of the type, by
// id, strictly after the cursor, with the limit bounded to 1..1000.
func TestFakeFilesPagesAsTheHost(t *testing.T) {
	h := &addontest.Host{Files: map[string]addon.Node{}}
	for i := range 1002 {
		id := fmt.Sprintf("v%04d", i)
		h.Files[id] = addon.Node{ID: id, MIME: "video/mp4"}
	}
	h.Files["dir"] = addon.Node{ID: "dir", IsDir: true}
	h.Files["note"] = addon.Node{ID: "note", MIME: "text/plain"}
	h.Files["v9999"] = addon.Node{ID: "v9999", MIME: "video/mp4", Trashed: true}
	files := func(after string, limit int) []addon.Node {
		t.Helper()
		page, err := h.Nodes().Files(t.Context(), "video/", after, limit)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	if page := files("", 0); len(page) != 1 || page[0].ID != "v0000" {
		t.Errorf("a limit of 0 = %d files, want one", len(page))
	}
	if page := files("", 5000); len(page) != 1000 {
		t.Errorf("a limit of 5000 = %d files, want 1000", len(page))
	}
	if page := files("v0999", 10); len(page) != 2 || page[0].ID != "v1000" || page[1].ID != "v1001" {
		t.Errorf("after v0999 = %v, want v1000 and v1001 (no folder, no other type, nothing trashed)", page)
	}
}
