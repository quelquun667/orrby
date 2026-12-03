package api

// #352 (cross-check of #329): the cleanups that follow a failed or refused
// write run even when the session of the request ended meanwhile, which
// the transaction gate (inflight.RunTx) refuses for any other write. Each
// test ends the session of a request in flight, as a password reset does,
// and calls the cleanup with that request's context.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/inflight"
)

// endedCtx is the context of a request of alex whose session reset ended.
func endedCtx(t *testing.T, e *testEnv, alexID int64, reset func()) context.Context {
	t.Helper()
	g := e.srv.gate
	ctx, leave := g.Enter(context.Background(), g.Ticket(), alexID, []byte("a held session"))
	t.Cleanup(leave)
	reset()
	if !inflight.Ended(context.WithoutCancel(ctx)) {
		t.Fatal("the reset did not end the request")
	}
	return ctx
}

// #329: the object of a failed finish is queued for delete and deleted
// although the request's session ended.
func TestSessionClosedAbandonObjectStillRuns(t *testing.T) {
	u := newUploadEnv(t)
	key := orphanKey(77)
	if _, err := u.srv.storage.Put(t.Context(), key, strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	if err := u.srv.q.InsertUploadIntent(t.Context(), store.InsertUploadIntentParams{ObjectKey: key, UploadID: "u", Since: u.srv.now().Unix()}); err != nil {
		t.Fatal(err)
	}
	ctx := endedCtx(t, u.testEnv, u.alex.ID, func() { resetAlex(t, u) })
	u.srv.abandonObject(ctx, key)
	if n := u.count(`SELECT count(*) FROM upload_intents WHERE object_key = ?`, key); n != 0 {
		t.Errorf("the abandoned object's intent was not turned into a pending delete (%d left)", n)
	}
	if _, err := u.srv.storage.Stat(t.Context(), key); err == nil {
		t.Error("the abandoned object was not deleted")
	}
}

// #329: a refused upload is counted (upload.refused) although the
// request's session ended.
func TestSessionClosedNoteRefusedStillWrites(t *testing.T) {
	u := newUploadEnv(t)
	sp, err := u.srv.q.GetSpace(t.Context(), u.alexSpace)
	if err != nil {
		t.Fatal(err)
	}
	ctx := endedCtx(t, u.testEnv, u.alex.ID, func() { resetAlex(t, u) })
	u.srv.noteRefused(ctx, refusedUpload{user: u.alex, sp: sp, name: "big.bin", size: 9}, errQuotaExceeded)
	if n := u.count(`SELECT count(*) FROM audit_log WHERE action = 'upload.refused'`); n != 1 {
		t.Errorf("upload.refused lines = %d, want 1: the refusal of an ended session was not written", n)
	}
}

// #329: the line of a change already made is written although the
// request's session ended.
func TestSessionClosedAuditAloneAllStillWrites(t *testing.T) {
	u := newUploadEnv(t)
	ctx := endedCtx(t, u.testEnv, u.alex.ID, func() { resetAlex(t, u) })
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/admin/addons", nil)
	u.srv.auditAloneAll(r, []audit.Event{storageEvent("vault_reset")})
	if n := u.count(`SELECT count(*) FROM audit_log WHERE action = ?`, string(audit.StorageUpdate)); n != 1 {
		t.Errorf("%s lines = %d, want 1: the line of a change already made was not written", audit.StorageUpdate, n)
	}
}
