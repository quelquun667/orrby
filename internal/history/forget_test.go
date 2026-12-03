package history

import (
	"path/filepath"
	"testing"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
)

// TestForgetBlobsSkipsTheGoneOnes: an old content listed by the purge but
// deleted meanwhile (a purge of the trash took its node) is neither queued
// again nor returned, and does not move the floor.
func TestForgetBlobsSkipsTheGoneOnes(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := db.Migrate(ctx, d, dir, nil); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`INSERT INTO spaces (id, name, type) VALUES (1, 'Shared', 'managed')`,
		`INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (1, 1, 100)`,
		`INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at) VALUES ('kept', 'n', 1, 4, 200)`,
	} {
		if _, err := d.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	q := store.New(d)
	keys, err := forgetBlobs(ctx, q, []store.HistoryBlob{
		{ObjectKey: "gone", NodeID: "m", SpaceID: 1, Size: 4, ReleasedAt: 500},
		{ObjectKey: "kept", NodeID: "n", SpaceID: 1, Size: 4, ReleasedAt: 200},
	}, 1000, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0] != "kept" {
		t.Errorf("keys = %v, want [kept]", keys)
	}
	var queued, floor int64
	if err := d.QueryRowContext(ctx, `SELECT count(*) FROM pending_blob_deletes WHERE object_key = 'gone'`).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if queued != 0 {
		t.Errorf("the gone content was queued for delete again")
	}
	if err := d.QueryRowContext(ctx, `SELECT floor_at FROM history_spaces WHERE space_id = 1`).Scan(&floor); err != nil {
		t.Fatal(err)
	}
	if floor != 201 {
		t.Errorf("floor = %d, want 201 (past the content forgotten, not past the gone one)", floor)
	}
}
