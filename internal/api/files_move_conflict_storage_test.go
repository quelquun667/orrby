package api

import (
	"net/http"
	"testing"
)

// TestMoveConflictReplaceCountsTheTrashAtOnce: the Storage page keeps its
// answer for a minute, and the trash of a "Replace" must not wait for it, as
// the trash of DELETE /nodes/{id} does not (TestStorageReportMemoAndBudget).
func TestMoveConflictReplaceCountsTheTrashAtOnce(t *testing.T) {
	t.Parallel()
	f := newStorageFixture(t)
	f.addNode("rdest", f.alexSpace, "", "Replaced here", true)
	put := `INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size) VALUES (?, ?, ?, 'r.bin', 0, ?)`
	f.exec(put, "there", f.alexSpace, "rdest", 7)
	f.exec(put, "mine", f.alexSpace, nil, 3)
	before := f.report(f.alexC, "")
	rec := f.do(http.MethodPatch, "/api/v1/nodes/mine",
		map[string]any{"parentId": "rdest", "onConflict": "replace", "replaceId": "there"}, withCookie(f.alexC))
	wantStatus(t, rec, http.StatusOK)
	after := f.report(f.alexC, "")
	if got, want := after.Categories[6].Bytes, before.Categories[6].Bytes+7; got != want {
		t.Errorf("trash: %d B after the replace, want %d", got, want)
	}
	if after.TotalBytes != before.TotalBytes {
		t.Errorf("total %d B after the replace, want %d: the trash counts, and nothing was added", after.TotalBytes, before.TotalBytes)
	}
}
