package history

import (
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// w.txt: sam sees it in the listing but has no "view": Versions answers
// ErrNotFound, and Counts tells nothing of it either. Counts serves "Delete
// forever": only what the viewer may change is counted.
func TestCountsOnlyWhatViewerMayChange(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	if _, err := f.r.Versions(ctx, samID, idW); !errors.Is(err, addon.ErrNotFound) {
		t.Fatalf("Versions of w.txt as sam: %v", err)
	}
	for _, id := range []string{idW, idF1, idA} {
		if c, err := f.r.Counts(ctx, samID, []string{id}); err != nil || c != (addon.HistoryCounts{}) {
			t.Errorf("%s as sam, read only: %+v %v", id, c, err)
		}
	}
}

// s.txt sits in H, hidden from sam; an entry of its own gives sam "write"
// on it. Trashed, it is not in sam's trash (trashItemAllowed: he would not
// see it where it was), so emptying his trash erases none of its versions.
func TestCountTrashSkipsItemUnderHiddenFolder(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (2, '`+idS+`', 'user', 2, 'write')`,
		`UPDATE nodes SET deleted_at = 2800, trash_batch = 'b7' WHERE id = '`+idS+`'`,
		`INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at) VALUES ('ks0', '`+idS+`', 2, 13, 2000)`)
	if c, err := f.r.CountTrash(t.Context(), samID); err != nil || c != (addon.HistoryCounts{}) {
		t.Errorf("trash, sam: %+v %v", c, err)
	}
	if c, err := f.r.CountTrash(t.Context(), admID); err != nil || c.Versions != 2 || c.Bytes != 24 {
		t.Errorf("trash, admin: %+v %v", c, err)
	}
}
