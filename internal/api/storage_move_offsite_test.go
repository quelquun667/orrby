package api

import (
	"net/http"
	"testing"
)

// R7: "Copy now" of the backup copy is refused while a move runs (409
// storage_move_running), like the other backups (CROIS1100 F-1, mutation
// C4); nothing is copied.
func TestOffsiteRunDuringMove(t *testing.T) {
	o := newOffsiteEnv(t)
	wantStatus(t, o.put(offsiteBody(true, 1, "orrby-backups/")), http.StatusOK)
	o.openMove("freezing", "s3", "{}")
	wantError(t, o.do(http.MethodPost, "/api/v1/admin/backup/offsite/run", nil, withCookie(o.admin)),
		http.StatusConflict, "storage_move_running")
	settle(o.srv)
	if len(o.bucket.puts) != 0 {
		t.Errorf("copied during the move: %v", o.bucket.puts)
	}
}
