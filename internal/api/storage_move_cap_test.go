package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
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
