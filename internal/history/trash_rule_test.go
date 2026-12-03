package history

import (
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

const (
	idTT = "00000000-0000-4000-8000-000000000031"
	idU  = "00000000-0000-4000-8000-000000000032"
	idV  = "00000000-0000-4000-8000-000000000033"
)

// TT is in the trash with u.txt (sam may change it) and v.txt (inheritance
// cut: not his to change). By the trash's rule (trashItemAllowed in
// internal/api), TT is not in sam's trash: he cannot reach u.txt today, so
// he cannot read its versions nor count them either.
func TestTrashedNodeFollowsTrashRule(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (2, '` + idA + `', 'user', 2, 'write')`)
	f.node(idTT, 2, idA, "TT", true, "", 0, 1, 0)
	f.node(idU, 2, idTT, "u.txt", false, "ku", 3, 1, 0)
	f.node(idV, 2, idTT, "v.txt", false, "kv", 3, 0, 0)
	f.exec(
		`UPDATE nodes SET deleted_at = 2600, trash_batch = 'b9' WHERE id IN ('`+idTT+`', '`+idU+`', '`+idV+`')`,
		line(idU, 2, 1000, "baseline", idTT, "u.txt", false, "ku0", false, false),
		line(idU, 2, 2000, "content", idTT, "u.txt", false, "ku", false, false),
		`INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at) VALUES ('ku0', '`+idU+`', 2, 50, 2000)`,
	)
	// sam's trash holds t.txt (11 bytes), not TT.
	if c, err := f.r.CountTrash(ctx, samID); err != nil || c.Bytes != 11 {
		t.Fatalf("trash, sam: %+v %v", c, err)
	}
	if v, err := f.r.Versions(ctx, samID, idU); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("Versions of a file outside sam's trash: %d versions, err %v", len(v.Versions), err)
	}
	if c, err := f.r.Counts(ctx, samID, []string{idU}); err != nil || c != (addon.HistoryCounts{}) {
		t.Errorf("Counts of a file outside sam's trash: %+v %v", c, err)
	}
	// t.txt is in sam's trash: its versions are his to read.
	if _, err := f.r.Versions(ctx, samID, idT); err != nil {
		t.Errorf("Versions of a file in sam's trash: %v", err)
	}
	// Once v.txt is his to change, TT is in his trash, u.txt with it.
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (2, '` + idV + `', 'user', 2, 'write')`)
	if v, err := f.r.Versions(ctx, samID, idU); err != nil || len(v.Versions) == 0 {
		t.Errorf("Versions of a file in sam's trash: %d versions, err %v", len(v.Versions), err)
	}
}
