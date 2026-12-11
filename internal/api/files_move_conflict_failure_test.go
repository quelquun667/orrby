package api

import (
	"net/http"
	"testing"
)

// The disk refuses the move and the item cannot go back: the
// transaction commits (item in the trash, on both sides) and the request
// answers 500. The history says "delete" and no "move"; the item is in the
// trash list, not in the folder's; once the disk works again, it restores.
func TestMoveConflictMountedCommittedFailure(t *testing.T) {
	t.Parallel()
	mm := newMountedMove(t)
	mm.sp.failMove, mm.sp.failRestore = true, true
	code, body := mm.patch(mm.mine, map[string]any{"parentId": mm.dest, "onConflict": "replace", "replaceId": mm.there})
	if code != http.StatusInternalServerError {
		t.Fatalf("replace: %d %s; want 500", code, body)
	}
	if n := mm.count(`SELECT count(*) FROM node_events WHERE node_id = ? AND type = 'delete'`, mm.there); n != 1 {
		t.Errorf("%d delete events for the replaced item, want 1", n)
	}
	if n := mm.count(`SELECT count(*) FROM node_events WHERE node_id = ? AND type = 'move'`, mm.mine); n != 0 {
		t.Errorf("%d move events for the item that did not move, want 0", n)
	}
	rec := mm.do(http.MethodGet, "/api/v1/trash", nil, withCookie(mm.adminC))
	wantStatus(t, rec, http.StatusOK)
	found := false
	for _, it := range decodeAs[trashBody](t, rec).Items {
		found = found || it.ID == mm.there
	}
	if !found {
		t.Errorf("the replaced item is not in the trash list: %s", rec.Body)
	}
	// The disk works again: the item comes back where it was, on both sides.
	mm.sp.failMove, mm.sp.failRestore = false, false
	wantStatus(t, mm.do(http.MethodPost, "/api/v1/nodes/"+mm.there+"/restore", nil, withCookie(mm.adminC)), http.StatusOK)
	mm.wantInPlace(mm.there, "Dest/x.txt")
	mm.wantInPlace(mm.mine, "x.txt")
}
