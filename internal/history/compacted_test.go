package history

import (
	"context"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
)

const rK = "00000000-0000-4000-8000-000000000201"

// compactKeeper is a Keeper on the fixture's database whose clock is the
// returned pointer (Unix seconds).
func compactKeeper(f *fixture, now *int64) *Keeper {
	return NewKeeper(Options{
		DB:                      f.db,
		Now:                     func() time.Time { return time.Unix(*now, 0) },
		DefaultUnquotedMaxBytes: func(context.Context) int64 { return 7_000_000_000 },
	})
}

func (f *fixture) compactedAt(space int64) int64 {
	f.t.Helper()
	var v int64
	if err := f.db.QueryRowContext(f.t.Context(), `SELECT compacted_at FROM history_spaces WHERE space_id = ?`, space).Scan(&v); err != nil {
		f.t.Fatal(err)
	}
	return v
}

func (f *fixture) countLines(node string) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRowContext(f.t.Context(), `SELECT count(*) FROM node_history WHERE node_id = ?`, node).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// lineAt tells whether the node has a line dated at.
func (f *fixture) lineAt(node string, at int64) bool {
	f.t.Helper()
	var n int
	if err := f.db.QueryRowContext(f.t.Context(), `SELECT count(*) FROM node_history WHERE node_id = ? AND at = ?`, node, at).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n > 0
}

// A node with an old line that names a kept content (kx at 800) and the
// line of its state at the floor (900); floor 1000, content kx kept.
func (f *fixture) nodeUnderTheFloor() {
	f.exec(
		line(rK, 5, 800, "create", "", "k.txt", false, "kzx", false, false),
		line(rK, 5, 900, "content", "", "k.txt", false, "kzy", false, false),
		`INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at) VALUES ('kzx', '`+rK+`', 5, 4, 850)`,
	)
}

// After a purge, a space is compacted up to its floor.
func TestPurgeMovesCompactedAtToTheFloor(t *testing.T) {
	f := newFixture(t)
	now := int64(3000)
	k := compactKeeper(f, &now)
	if got := f.compactedAt(5); got != 0 {
		t.Fatalf("compacted_at = %d before the first purge, want 0", got)
	}
	if err := k.Purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := f.compactedAt(5); got != 1000 {
		t.Errorf("compacted_at = %d after a purge, want the floor 1000", got)
	}
}

// A space started again after Disable is compacted from the beginning: the
// line of a node that named a content kept (still listed at the old floor)
// is judged again at the new floor once that content is gone, though no
// line of the node is newer than the last compaction.
func TestRestartedSpaceIsCompactedFromTheBeginning(t *testing.T) {
	f := newFixture(t)
	f.nodeUnderTheFloor()
	now := int64(3000)
	k := compactKeeper(f, &now)
	ctx := t.Context()
	if err := k.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	if !f.lineAt(rK, 800) || !f.lineAt(rK, 900) {
		t.Fatalf("the first purge changed the lines of the node (800: %v, 900: %v)", f.lineAt(rK, 800), f.lineAt(rK, 900))
	}
	if err := k.Disable(ctx); err != nil {
		t.Fatal(err)
	}
	// Its node is deleted for good while the history is off: the content
	// goes with it, no line is written.
	f.exec(`DELETE FROM history_blobs WHERE object_key = 'kzx'`)
	now = 2000
	if err := k.Enable(ctx, addon.HistorySettings{Retention: 30 * 24 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	if got := f.compactedAt(5); got != 0 {
		t.Errorf("compacted_at = %d after the space started again, want 0", got)
	}
	now = 3000
	if err := k.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	if f.lineAt(rK, 800) {
		t.Error("the line that named a content no longer kept survived the purge after the restart")
	}
	if !f.lineAt(rK, 900) || !f.lineAt(rK, 2000) {
		t.Errorf("the line of the state at the floor or the gone line is missing (900: %v, 2000: %v)", f.lineAt(rK, 900), f.lineAt(rK, 2000))
	}
	if got := f.compactedAt(5); got != 2000 {
		t.Errorf("compacted_at = %d after the purge, want the new floor 2000", got)
	}
}

// A content forgotten (aged out) lowers the start of the next compaction:
// the line that named it, kept while the content was kept, is judged again.
func TestForgottenContentIsCompactedAgain(t *testing.T) {
	f := newFixture(t)
	f.nodeUnderTheFloor()
	now := int64(3000)
	k := compactKeeper(f, &now)
	ctx := t.Context()
	if err := k.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	if !f.lineAt(rK, 800) {
		t.Fatal("the line naming a kept content was compacted away")
	}
	err := k.keeperTx(ctx, func(q *store.Queries) error {
		_, err := forgetBlobs(ctx, q, []store.HistoryBlob{{ObjectKey: "kzx", NodeID: rK, SpaceID: 5, Size: 4, ReleasedAt: 850}}, now, true)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	if f.lineAt(rK, 800) {
		t.Error("the line of a forgotten content was not compacted by the next purge")
	}
	if !f.lineAt(rK, 900) || f.countLines(rK) != 1 {
		t.Errorf("lines of the node = %d, want only the state at the floor", f.countLines(rK))
	}
}

// A space that follows the history from its creation, over a row left
// behind under its id (stopped, compacted up to an old floor), is
// compacted from the beginning too.
func TestFollowNewSpaceResetsCompactedAt(t *testing.T) {
	f := newFixture(t)
	f.exec(
		`INSERT INTO spaces (id, name, type) VALUES (9, 'New', 'managed')`,
		`INSERT INTO history_spaces (space_id, recording, floor_at, compacted_at) VALUES (9, 0, 500, 500)`,
	)
	if err := store.New(f.db).HistoryFollowNewSpace(t.Context(), store.HistoryFollowNewSpaceParams{SpaceID: 9, FloorAt: 2000}); err != nil {
		t.Fatal(err)
	}
	if got := f.compactedAt(9); got != 0 {
		t.Errorf("compacted_at = %d after the space followed the history again, want 0", got)
	}
}
