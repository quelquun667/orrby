package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// Cap fixed by the settings: the same on both storages, so the check
// announces no change of the cap, and the start needs no acceptance. The
// real historyCapFor and settings, no test hook.
func TestStorageMoveCheckFixedCap(t *testing.T) {
	e, admin, fm, _ := newMoveEnv(t)
	// Without the settings' cap, the disk's 10% and S3's 50 GB differ.
	rec := e.do(http.MethodPost, "/api/v1/admin/storage/move/check", s3MoveBody("orrby/", false), withCookie(admin))
	var before storageMoveCheckJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &before); err != nil || before.HistoryCap == nil {
		t.Fatalf("check without a fixed cap = %d %s", rec.Code, rec.Body.String())
	}
	if err := e.srv.q.HistorySetSettings(t.Context(), store.HistorySetSettingsParams{RetentionSeconds: 30 * 86400, UnquotedMaxBytes: 20e9}); err != nil {
		t.Fatal(err)
	}
	rec = e.do(http.MethodPost, "/api/v1/admin/storage/move/check", s3MoveBody("orrby/", false), withCookie(admin))
	var chk storageMoveCheckJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &chk); err != nil || chk.HistoryCap != nil {
		t.Fatalf("check = %d %s", rec.Code, rec.Body.String())
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/move", s3MoveBody("orrby/", false), withCookie(admin)), http.StatusAccepted)
	if fm.count("start") != 1 {
		t.Errorf("starts = %d", fm.count("start"))
	}
}

// The bytes the check says the switch will prune are the bytes the purge
// then deletes once the storage is S3: a real database with old versions
// past the target's cap, the real Keeper after the switch. The disk is 2 TB,
// so the local cap is 200 GB and S3's is 50 GB.
func TestStorageMoveCheckPrunedBytesMatchPurge(t *testing.T) {
	e, admin, _, _ := newMoveEnv(t)
	const total = 2_000_000_000_000
	e.srv.diskStats = func(string) (uint64, uint64, error) { return total, total / 2, nil }
	e.exec(`INSERT INTO spaces (name, type) VALUES ('Shared', 'managed')`)
	var spaceID int64
	if err := e.db.QueryRowContext(t.Context(), `SELECT id FROM spaces WHERE name = 'Shared'`).Scan(&spaceID); err != nil {
		t.Fatal(err)
	}
	// Four old versions of 40 GB: 160 GB, within the local 200 GB, past S3's 50 GB.
	now := e.srv.now().Unix()
	for i, key := range []string{"old-1", "old-2", "old-3", "old-4"} {
		e.exec(`INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at) VALUES (?, ?, ?, 40000000000, ?)`,
			key, "node-"+key, spaceID, now-1000+int64(i))
	}
	sum := func() int64 {
		var n int64
		if err := e.db.QueryRowContext(t.Context(), `SELECT coalesce(sum(size), 0) FROM history_blobs`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// On the local disk, the purge keeps all four.
	if err := e.srv.history.Purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := sum(); got != 160_000_000_000 {
		t.Fatalf("the purge on the local storage left %d bytes, want 160 GB", got)
	}

	rec := e.do(http.MethodPost, "/api/v1/admin/storage/move/check", s3MoveBody("orrby/", false), withCookie(admin))
	var chk storageMoveCheckJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &chk); err != nil || chk.HistoryCap == nil {
		t.Fatalf("check = %d %s", rec.Code, rec.Body.String())
	}
	if chk.HistoryCap.From != 200_000_000_000 || chk.HistoryCap.To != 50_000_000_000 || chk.HistoryCap.PrunedBytes != 120_000_000_000 {
		t.Fatalf("historyCap = %+v, want 200 GB to 50 GB pruning 120 GB", *chk.HistoryCap)
	}

	// The switch: the Holder now reports S3, as the engine's switch does.
	cur, _ := e.srv.blobs.Current()
	e.srv.blobs.Set(cur, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	before := sum()
	if err := e.srv.history.Purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := before - sum(); got != chk.HistoryCap.PrunedBytes {
		t.Errorf("the purge deleted %d bytes, the check said %d", got, chk.HistoryCap.PrunedBytes)
	}
	var kept string
	if err := e.db.QueryRowContext(t.Context(), `SELECT object_key FROM history_blobs`).Scan(&kept); err != nil || kept != "old-4" {
		t.Errorf("the version kept = %q, %v, want the newest (old-4)", kept, err)
	}
}
