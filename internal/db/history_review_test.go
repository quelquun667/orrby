package db

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
)

func nullStr(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }

// compactAll runs HistoryCompact until it answers 0, as the purge does.
func compactAll(t *testing.T, q *store.Queries, from, floor int64) {
	t.Helper()
	for {
		n, err := q.HistoryCompact(t.Context(), store.HistoryCompactParams{SpaceID: 1, FromAt: from, FloorAt: floor, MaxRows: 500})
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return
		}
	}
}

// A node deleted for good while the history was stopped must not come back
// in the rebuilds after the restart (its last line was "create"), and its
// older lines stay listable.
func TestHistoryNoGhostAfterRestart(t *testing.T) {
	db := historyBase(t)
	q := store.New(db)
	ctx := t.Context()
	historyStep(t, db, 100, `INSERT INTO nodes (id, space_id, name, is_dir, size, object_key) VALUES ('g', 1, 'ghost.txt', 0, 1, 'kg')`)
	if err := q.HistoryStopRecording(ctx); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `DELETE FROM nodes WHERE id = 'g'`)
	if n, err := q.HistoryStartSpace(ctx, store.HistoryStartSpaceParams{SpaceID: 1, FloorAt: 1000}); err != nil || n != 1 {
		t.Fatalf("restart = %d, %v", n, err)
	}
	if _, err := q.HistoryBaseline(ctx, store.HistoryBaselineParams{SpaceID: 1, At: 1000}); err != nil {
		t.Fatal(err)
	}
	if got := queryStrings(t, db, `SELECT kind || ':' || at || ':' || name FROM node_history WHERE node_id = 'g' ORDER BY id`); strings.Join(got, " ") != "create:100:ghost.txt gone:1000:ghost.txt" {
		t.Errorf("lines of the ghost = %v, want its create and a gone at the floor", got)
	}
	compactAll(t, q, 0, 1000)
	root, err := q.HistoryRootAt(ctx, store.HistoryRootAtParams{SpaceID: 1, At: 2000})
	if err != nil {
		t.Fatal(err)
	}
	all, _ := q.HistorySpaceAt(ctx, store.HistorySpaceAtParams{SpaceID: 1, At: 2000})
	if len(root) != 0 || len(all) != 0 {
		t.Errorf("root at 2000 = [%s], space = [%s]; want nothing", describe(root), describe(all))
	}
	// A second restart, with a node still there and the ghost already
	// buried, writes nothing.
	mustExec(t, db, `INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('alive', 1, 'alive', 1)`)
	if err := q.HistoryStopRecording(ctx); err != nil {
		t.Fatal(err)
	}
	before := count(t, db, `SELECT count(*) FROM node_history`)
	if n, _ := q.HistoryStartSpace(ctx, store.HistoryStartSpaceParams{SpaceID: 1, FloorAt: 3000}); n != 1 {
		t.Fatalf("second restart = %d", n)
	}
	if got := count(t, db, `SELECT count(*) FROM node_history`); got != before {
		t.Errorf("second restart wrote %d lines, want 0", got-before)
	}
}

// history_blobs has one owner per object key: the first node that released
// it. The rule (CONTRIBUTING.md) is that no node is given the object key of
// another; this documents what the table does when it is broken: the second
// release is ignored, and the deletion of the second node does not take the
// old version of the first.
func TestHistoryBlobKeyHasOneOwner(t *testing.T) {
	db := historyBase(t)
	mustExec(t, db,
		`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key) VALUES ('x', 1, 'x', 0, 1, 'A'), ('y', 1, 'y', 0, 1, 'A')`,
		`UPDATE nodes SET object_key = 'B' WHERE id = 'x'`,
		`UPDATE nodes SET object_key = 'C' WHERE id = 'y'`)
	if got := queryStrings(t, db, `SELECT object_key || ':' || node_id FROM history_blobs`); strings.Join(got, " ") != "A:x" {
		t.Errorf("history_blobs = %v, want A owned by x only (the first release)", got)
	}
	mustExec(t, db, `DELETE FROM nodes WHERE id = 'y'`)
	if n := count(t, db, `SELECT count(*) FROM pending_blob_deletes WHERE object_key = 'A'`); n != 0 {
		t.Errorf("A queued for deletion by the deletion of y, which does not own it")
	}
	mustExec(t, db, `DELETE FROM nodes WHERE id = 'x'`)
	if n := count(t, db, `SELECT count(*) FROM pending_blob_deletes WHERE object_key = 'A'`); n != 1 {
		t.Errorf("A queued %d times by the deletion of x, its owner; want 1", n)
	}
}

// The floor is an int64 (sqlc typed it interface{} and a time.Time was
// written as text), and HistoryCompact with a from_at gives the same result
// as one over the whole space: each run leaves the last line before its
// floor, and only that.
func TestHistoryAdvanceFloorIsAnInteger(t *testing.T) {
	db, q := historyStory(t)
	ctx := t.Context()
	_ = int64(0) + store.HistoryAdvanceFloorParams{}.FloorAt // does not compile if it is interface{}
	if err := q.HistoryAdvanceFloor(ctx, store.HistoryAdvanceFloorParams{SpaceID: 1, FloorAt: 850}); err != nil {
		t.Fatal(err)
	}
	if got := queryStrings(t, db, `SELECT typeof(floor_at) FROM history_spaces WHERE space_id = 1`); strings.Join(got, "") != "integer" {
		t.Errorf("typeof(floor_at) = %v", got)
	}
	// As the purge: the old contents released before the floor go first;
	// b at 300 names the one released at 950, still kept.
	mustExec(t, db, `DELETE FROM history_blobs WHERE released_at < 850`)
	compactAll(t, q, 0, 850)
	if got := queryStrings(t, db, `SELECT node_id || ':' || at FROM node_history WHERE space_id = 1 ORDER BY id`); strings.Join(got, " ") != "D:100 b:300 a:500 b:800 a:900 b:950" {
		t.Errorf("lines after the floor 850 = %v", got)
	}
	// Second run: only the nodes with a line in [850, 960) are visited.
	if err := q.HistoryAdvanceFloor(ctx, store.HistoryAdvanceFloorParams{SpaceID: 1, FloorAt: 960}); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `DELETE FROM history_blobs WHERE released_at < 960`)
	compactAll(t, q, 850, 960)
	if got := queryStrings(t, db, `SELECT node_id || ':' || at FROM node_history WHERE space_id = 1 ORDER BY id`); strings.Join(got, " ") != "D:100 a:900 b:950" {
		t.Errorf("lines after the floor 960 = %v", got)
	}
}

// The children of a folder under the floor are the same before and after a
// compaction (nothing is lost from the floor up).
func TestHistoryCompactKeepsTheFloorState(t *testing.T) {
	_, q := historyStory(t)
	ctx := t.Context()
	before, _ := q.HistoryChildrenAt(ctx, store.HistoryChildrenAtParams{SpaceID: 1, ParentID: nullStr("D"), At: 850})
	compactAll(t, q, 0, 850)
	after, _ := q.HistoryChildrenAt(ctx, store.HistoryChildrenAtParams{SpaceID: 1, ParentID: nullStr("D"), At: 850})
	if describe(before) != describe(after) || describe(before) == "" {
		t.Errorf("D at the floor: before [%s], after [%s]", describe(before), describe(after))
	}
}

// Mutation: the trigger meta without `NEW.object_key IS OLD.object_key`
// rewrote the digest and the type of the old lines of an object when a
// version was made current again with a new type.
func TestHistoryMetaKeepsTheOldLines(t *testing.T) {
	db := historyBase(t)
	mustExec(t, db,
		`INSERT INTO nodes (id, space_id, name, is_dir, size, mime, object_key, sha256) VALUES ('f', 1, 'f', 0, 1, 'text/plain', 'k1', '`+shaA+`')`,
		`UPDATE nodes SET object_key = 'k2', size = 2 WHERE id = 'f'`,
		`UPDATE nodes SET sha256 = '`+shaB+`' WHERE id = 'f'`,
		`UPDATE nodes SET object_key = 'k1', size = 1, mime = 'image/png' WHERE id = 'f'`)
	if got := queryStrings(t, db, `SELECT kind || ':' || coalesce(sha256, '-') || ':' || mime FROM node_history WHERE object_key = 'k1' ORDER BY id`); strings.Join(got, ",") != "create:"+shaA+":text/plain,content:-:image/png" {
		t.Errorf("k1 lines = %v", got)
	}
}
