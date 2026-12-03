package api

// #352 (review of #329, finding 1): the file handlers and the finish of a tus
// upload write with a context detached from the request
// (context.WithoutCancel), which a change of the account does not cancel.
// They must still write nothing once the session that let them in ended.

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/inflight"
)

// holdRaw is holdRequest for a raw body with its own headers.
func holdRaw(t *testing.T, e *testEnv, method, path string, data []byte, headers map[string]string, cookie *http.Cookie) (send func() *httptest.ResponseRecorder) {
	t.Helper()
	g := &heldBody{started: make(chan struct{}), release: make(chan struct{}), data: bytes.NewReader(data)}
	r := httptest.NewRequestWithContext(t.Context(), method, path, g)
	r.Header.Set("Origin", testOrigin)
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); e.h.ServeHTTP(rec, r) }()
	select {
	case <-g.started:
	case <-done:
		t.Fatalf("%s %s answered %d before reading its body: %s", method, path, rec.Code, rec.Body.String())
	}
	return func() *httptest.ResponseRecorder {
		close(g.release)
		<-done
		return rec
	}
}

// resetAlex is the admin's reset of alex's password, which ends alex's
// sessions.
func resetAlex(t *testing.T, u *uploadEnv) {
	t.Helper()
	wantStatus(t, u.do(http.MethodPatch, userPath(u.alex.ID), map[string]any{"password": "another-password-2"}, withCookie(u.adminC)), http.StatusOK)
}

// The review's probe: a folder asked for by a session that a reset ended
// while its body was held answered 201 and was created.
func TestSessionClosedFolderCreateAcrossPasswordReset(t *testing.T) {
	u := newUploadEnv(t)
	send := holdRequest(t, u.testEnv, http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": u.alexSpace, "name": "late"}, u.alexC)
	resetAlex(t, u)
	wantError(t, send(), http.StatusUnauthorized, "unauthenticated")
	if n := u.count(`SELECT count(*) FROM nodes WHERE name = 'late'`); n != 0 {
		t.Errorf("the ended session created %d folder(s)", n)
	}
}

// A rename (PATCH /nodes/{id}, detached like the other file writes) held
// across a reset renames nothing.
func TestSessionClosedRenameAcrossPasswordReset(t *testing.T) {
	u := newUploadEnv(t)
	rec := u.do(http.MethodPost, "/api/v1/nodes", map[string]any{"spaceId": u.alexSpace, "name": "kept"}, withCookie(u.alexC))
	wantStatus(t, rec, http.StatusCreated)
	id := decodeJSONBody[struct {
		Node struct{ ID string } `json:"node"`
	}](t, rec).Node.ID
	send := holdRequest(t, u.testEnv, http.MethodPatch, "/api/v1/nodes/"+id, map[string]any{"name": "renamed"}, u.alexC)
	resetAlex(t, u)
	wantError(t, send(), http.StatusUnauthorized, "unauthenticated")
	if n := u.count(`SELECT count(*) FROM nodes WHERE name = 'renamed'`); n != 0 {
		t.Errorf("the ended session renamed %d node(s)", n)
	}
}

// Trash, restore, delete for good and empty the trash read no body: their
// window is the run of the handler. They write through withTx and purgeTx
// on context.WithoutCancel(r.Context()); a transaction on a detached
// context of an ended request is refused, and a Cleanup context is not.
func TestSessionClosedDetachedTransactionRefused(t *testing.T) {
	u := newUploadEnv(t)
	g := u.srv.gate
	ctx, leave := g.Enter(context.Background(), g.Ticket(), u.alex.ID, []byte("a held session"))
	defer leave()
	resetAlex(t, u)
	detached := context.WithoutCancel(ctx)
	if !inflight.Ended(detached) {
		t.Fatal("a detached context of an ended request is not seen as ended")
	}
	wrote := false
	write := func(*store.Queries) error { wrote = true; return nil }
	if err := u.srv.withTx(detached, write); !errors.Is(err, inflight.ErrEnded) {
		t.Errorf("withTx on a detached ended request: err = %v, want ErrEnded", err)
	}
	//nolint:nilnil // nothing set aside
	if err := u.srv.purgeTx(detached, func(*store.Queries) (*purge, error) { wrote = true; return nil, nil }); !errors.Is(err, inflight.ErrEnded) {
		t.Errorf("purgeTx on a detached ended request: err = %v, want ErrEnded", err)
	}
	if wrote {
		t.Error("a transaction of an ended request ran its writes")
	}
	if err := u.srv.withTx(inflight.Cleanup(ctx), write); err != nil || !wrote {
		t.Errorf("a cleanup of an ended request: err = %v, ran %v", err, wrote)
	}
}

// The review's probe: the last chunk of a tus upload held across a reset
// answered 204 and the file was created. tusd reads the body on (it relays
// only its own causes), so the finish's transaction must refuse.
func TestSessionClosedTusFinishAcrossPasswordReset(t *testing.T) {
	u := newUploadEnv(t)
	loc := u.mustCreate(u.alexC, 4, u.alexMeta("late.txt"))
	send := holdRaw(t, u.testEnv, http.MethodPatch, loc, []byte("late"), map[string]string{
		"Tus-Resumable": "1.0.0", "Content-Type": "application/offset+octet-stream", "Upload-Offset": "0",
	}, u.alexC)
	resetAlex(t, u)
	rec := send()
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401; body %s", rec.Code, rec.Body.String())
	}
	if n := u.count(`SELECT count(*) FROM nodes WHERE name = 'late.txt'`); n != 0 {
		t.Errorf("the ended session's upload created %d file(s)", n)
	}
}

// #352, finding 3: revoking an API token ends its requests in flight, and
// only its own.
func TestSessionClosedTokenRevokeEndsItsRequests(t *testing.T) {
	u := newUploadEnv(t)
	type created struct {
		Token  struct{ ID int64 } `json:"token"`
		Secret string             `json:"secret"`
	}
	mint := func(name string) created {
		rec := u.do(http.MethodPost, "/api/v1/account/tokens", map[string]any{"name": name, "scope": "read_write"}, withCookie(u.alexC))
		wantStatus(t, rec, http.StatusCreated)
		return decodeJSONBody[created](t, rec)
	}
	a, b := mint("a"), mint("b")
	hold := func(tok created, name string) func() *httptest.ResponseRecorder {
		raw := []byte(`{"spaceId":` + strconv.FormatInt(u.alexSpace, 10) + `,"name":"` + name + `"}`)
		return holdRaw(t, u.testEnv, http.MethodPost, "/api/v1/nodes", raw, map[string]string{
			"Content-Type": "application/json", "Authorization": "Bearer " + tok.Secret,
		}, nil)
	}
	sendA, sendB := hold(a, "by-a"), hold(b, "by-b")
	wantStatus(t, u.do(http.MethodDelete, "/api/v1/account/tokens/"+strconv.FormatInt(a.Token.ID, 10), nil, withCookie(u.alexC)), http.StatusNoContent)
	wantError(t, sendA(), http.StatusUnauthorized, "unauthenticated")
	wantStatus(t, sendB(), http.StatusCreated)
	if n := u.count(`SELECT count(*) FROM nodes WHERE name = 'by-a'`); n != 0 {
		t.Errorf("the revoked token's request created %d folder(s)", n)
	}
}
