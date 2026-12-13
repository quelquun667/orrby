package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// Cap fixed by the settings: the same on both storages, so the check
// announces no change of the cap, and the start needs no acceptance.
func TestStorageMoveCheckFixedCap(t *testing.T) {
	e, admin, fm, _ := newMoveEnv(t)
	e.srv.testHookHistoryCap = func(string) int64 { return 20e9 }
	rec := e.do(http.MethodPost, "/api/v1/admin/storage/move/check", s3MoveBody("orrby/", false), withCookie(admin))
	var chk storageMoveCheckJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &chk); err != nil || chk.HistoryCap != nil {
		t.Fatalf("check = %d %s", rec.Code, rec.Body.String())
	}
	wantStatus(t, e.do(http.MethodPost, "/api/v1/admin/storage/move", s3MoveBody("orrby/", false), withCookie(admin)), http.StatusAccepted)
	if fm.count("start") != 1 {
		t.Errorf("starts = %d", fm.count("start"))
	}
}
