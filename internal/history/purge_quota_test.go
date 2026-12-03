package history

import (
	"strconv"
	"testing"
)

// blobsLeft counts the test's old contents (keys p...) still listed for a
// space; the fixture's own, newer ones stay.
func (f *fixture) blobsLeft(space int64) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRowContext(f.t.Context(),
		`SELECT count(*) FROM history_blobs WHERE space_id = ? AND object_key LIKE 'p%'`, space).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// TestPurgeCapsFollowTheEffectiveQuota: the purge itself (not only the room
// and the usage shown) caps the old versions of a space by its effective
// quota (#274). A person whose only limit comes from a group (1000, cap 500)
// and a team space with its own quota (600, cap 300) each hold three old
// contents of 300 bytes, older than the fixture's: they are forgotten, the
// oldest first. With the owner's own quota alone (the old behaviour) nothing
// would be forgotten.
func TestPurgeCapsFollowTheEffectiveQuota(t *testing.T) {
	f := newFixture(t)
	f.exec(
		`UPDATE users SET quota_bytes = NULL WHERE id = 1`,
		`INSERT INTO groups (id, name, quota_bytes) VALUES (1, 'HR', 1000)`,
		`INSERT INTO group_members (group_id, user_id) VALUES (1, 1)`,
		`UPDATE spaces SET quota_bytes = 600 WHERE id = 2`,
	)
	for _, sp := range []int64{1, 2} {
		for i, at := range []int64{1000, 1100, 1200} {
			id := strconv.FormatInt(sp, 10)
			f.exec(`INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at) VALUES ('p` +
				id + string(rune('a'+i)) + `', 'n` + id + `', ` + id + `, 300, ` + strconv.FormatInt(at, 10) + `)`)
		}
	}
	if n := f.blobsLeft(1) + f.blobsLeft(2); n != 6 {
		t.Fatalf("setup: %d old contents, want 6", n)
	}
	now := int64(2200)
	k := compactKeeper(f, &now)
	if err := k.Purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, sp := range []int64{1, 2} {
		if n := f.blobsLeft(sp); n != 0 {
			t.Errorf("space %d: %d old contents left, want 0 (the cap follows the effective quota)", sp, n)
		}
	}
}
