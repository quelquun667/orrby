package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

func moveRefusalOf(t *testing.T, e *testEnv, c reqOpt, body any) (check, start string) {
	t.Helper()
	rec := e.do(http.MethodPost, "/api/v1/admin/storage/move/check", body, c)
	wantStatus(t, rec, http.StatusOK)
	var chk storageMoveCheckJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &chk); err != nil {
		t.Fatal(err)
	}
	rec = e.do(http.MethodPost, "/api/v1/admin/storage/move", body, c)
	if rec.Code != http.StatusUnprocessableEntity {
		return chk.Refusal, ""
	}
	var out struct {
		Error struct {
			Code    string             `json:"code"`
			Details moveRefusedDetails `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Error.Code != moveRefusedCode {
		t.Fatalf("start: %s", rec.Body.String())
	}
	return chk.Refusal, out.Error.Details.Refusal
}

// TestMoveRefusedDuringPass: no move starts while a pass is open, paused
// included (écart 9, R6): the check and the start say files_crypt_running.
func TestMoveRefusedDuringPass(t *testing.T) {
	e, admin, fm, _ := newMoveEnv(t)
	c := withCookie(admin)
	for _, st := range []filecrypt.State{filecrypt.StateEncrypting, filecrypt.StateDecrypting} {
		e.srv.factory.Crypt().SetState(st)
		if chk, start := moveRefusalOf(t, e, c, s3MoveBody("/next", true)); chk != "files_crypt_running" || start != "files_crypt_running" {
			t.Errorf("%s: check %q, start %q", st, chk, start)
		}
	}
	if n := fm.count("start"); n != 0 {
		t.Errorf("the engine started %d moves", n)
	}
}

// TestMoveToLocalRefusedWhenOn: in state on, the local disk is refused as
// a target (files_encrypted); another bucket is not refused for that.
func TestMoveToLocalRefusedWhenOn(t *testing.T) {
	e, admin, _, _ := newMoveEnv(t)
	c := withCookie(admin)
	e.srv.factory.Crypt().SetState(filecrypt.StateOn)
	local := map[string]any{"target": map[string]any{"backend": "local"}, "acceptHistoryCap": true}
	if chk, start := moveRefusalOf(t, e, c, local); chk != "files_encrypted" || start != "files_encrypted" {
		t.Errorf("to local in on: check %q, start %q", chk, start)
	}
	if chk, _ := moveRefusalOf(t, e, c, s3MoveBody("/next", true)); chk == "files_encrypted" || chk == "files_crypt_running" {
		t.Errorf("to S3 in on: %q", chk)
	}
}

// TestEraseOldRefusedDuringPass: "Erase the old storage" lists the current
// storage too: refused while a pass is open, paused included (A-M4).
func TestEraseOldRefusedDuringPass(t *testing.T) {
	e, admin, _, _ := newMoveEnv(t)
	c := withCookie(admin)
	e.srv.mover = newEngineMover(e.srv)
	e.openMove("switched", "local", "{}")
	e.setMove(`source_kind = 's3', source_json = ?`, `{"endpoint":"http://192.168.1.20:9000","bucket":"orrby-old","prefix":"o/"}`)
	erase := func() *json.RawMessage {
		rec := e.do(http.MethodPost, "/api/v1/admin/storage/old/erase", map[string]any{"confirm": true}, c)
		raw := json.RawMessage(rec.Body.Bytes())
		return &raw
	}
	for _, st := range []filecrypt.State{filecrypt.StateEncrypting, filecrypt.StateDecrypting} {
		e.srv.factory.Crypt().SetState(st)
		rec := e.do(http.MethodPost, "/api/v1/admin/storage/old/erase", map[string]any{"confirm": true}, c)
		wantError(t, rec, http.StatusConflict, "files_crypt_running")
	}
	e.srv.factory.Crypt().SetState(filecrypt.StateOn)
	if b := erase(); strings.Contains(string(*b), "files_crypt_running") {
		t.Errorf("in state on: %s", *b)
	}
}
