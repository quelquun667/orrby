package history

import (
	"context"
	"testing"
	"time"
)

// unquotedOldBytes sums the test's old contents (keys p...) of the spaces
// without a quota of the fixture (2 and 5).
func (f *fixture) unquotedOldBytes() int64 {
	f.t.Helper()
	var n int64
	if err := f.db.QueryRowContext(f.t.Context(),
		`SELECT coalesce(sum(size), 0) FROM history_blobs WHERE space_id IN (2, 5) AND object_key LIKE 'p%'`).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// TestPrunedAtCap: the preview of a storage move's confirmation counts what
// the purge deletes under a common cap of the spaces without a quota,
// whole versions from the space that holds the most, and the purge then
// deletes exactly that. Space 2 (no owner) holds three old contents of
// 600 MB, space 5 two of 500 MB (2.8 GB with the fixture's 127 bytes):
// under 1 GB the purge takes 600, 600, 500, then 600 MB again, 2.3 GB (one
// version past the cap: 500 MB left). Under 7 GB nothing; under a cap the
// settings hold (2.5 GB) the cap given is not the one in force. The chunk
// of 2 makes the preview read a space's oldest contents again, further.
func TestPrunedAtCap(t *testing.T) {
	chunk := keepBlobChunk
	keepBlobChunk = 2
	t.Cleanup(func() { keepBlobChunk = chunk })
	f := newFixture(t)
	f.exec(
		`INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at) VALUES
			('p2a', 'n2', 2, 600000000, 1000), ('p2b', 'n2', 2, 600000000, 1100), ('p2c', 'n2', 2, 600000000, 1200),
			('p5a', 'n5', 5, 500000000, 1000), ('p5b', 'n5', 5, 500000000, 1100)`,
	)
	now := int64(2200)
	var defaultCap int64 = 1_000_000_000
	k := NewKeeper(Options{
		DB:                      f.db,
		Now:                     func() time.Time { return time.Unix(now, 0) },
		DefaultUnquotedMaxBytes: func(context.Context) int64 { return defaultCap },
	})

	for _, tc := range []struct {
		name string
		cap  int64
		want int64
	}{
		{"within the cap", 7_000_000_000, 0},
		{"under 1 GB", 1_000_000_000, 2_300_000_000},
		{"below the bounds: 1 GB", 1, 2_300_000_000},
	} {
		got, err := k.PrunedAtCap(t.Context(), tc.cap)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("%s: PrunedAtCap(%d) = %d, want %d", tc.name, tc.cap, got, tc.want)
		}
	}

	// The settings' own cap wins over the default given.
	f.exec(`INSERT INTO history_settings (id, retention_seconds, unquoted_max_bytes) VALUES (1, 2592000, 2500000000)`)
	if got, err := k.PrunedAtCap(t.Context(), 1_000_000_000); err != nil || got != 600_000_000 {
		t.Errorf("with a cap in the settings: PrunedAtCap = %d, %v, want 600000000 (the settings' 2.5 GB)", got, err)
	}
	f.exec(`DELETE FROM history_settings`)

	// The purge itself, under the same default cap, deletes what the
	// preview said.
	before := f.unquotedOldBytes()
	want, err := k.PrunedAtCap(t.Context(), defaultCap)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := before - f.unquotedOldBytes(); got != want {
		t.Errorf("the purge deleted %d bytes of old versions, the preview said %d", got, want)
	}
	if got, err := k.PrunedAtCap(t.Context(), defaultCap); err != nil || got != 0 {
		t.Errorf("after the purge: PrunedAtCap = %d, %v, want 0", got, err)
	}
}

// TestPrunedAtCapNoHistory: no history left, nothing to delete, whatever
// the cap.
func TestPrunedAtCapNoHistory(t *testing.T) {
	f := newFixture(t)
	f.exec(`DELETE FROM history_blobs`, `DELETE FROM history_spaces`, `DELETE FROM node_history`)
	k := NewKeeper(Options{DB: f.db})
	if got, err := k.PrunedAtCap(t.Context(), 1); err != nil || got != 0 {
		t.Errorf("PrunedAtCap = %d, %v, want 0", got, err)
	}
}
