package api

import (
	"net/http"
	"testing"
)

// TestDeleteUserQueuesBlobsWithTheRows: deleting a user queues the objects
// of their personal space in the transaction that deletes it; with S3 down
// after the commit, they stay queued for the cleanup, and only theirs.
func TestDeleteUserQueuesBlobsWithTheRows(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	admin := e.setupAdmin()
	alexID := e.createUser(admin, "alex", false)
	const live, trashed, other = "11111111-1111-4111-8111-111111111111",
		"22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
	e.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key)
		SELECT 'a1', id, 'a.txt', 0, 4, ? FROM spaces WHERE owner_id = ?`, live, alexID)
	e.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key, deleted_at)
		SELECT 'a2', id, 'b.txt', 0, 4, ?, 1 FROM spaces WHERE owner_id = ?`, trashed, alexID)
	e.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key)
		SELECT 'o1', id, 'c.txt', 0, 4, ? FROM spaces WHERE owner_id = (SELECT id FROM users WHERE username = 'admin')`, other)
	down := &downDeletes{Storage: e.srv.storage}
	e.srv.storage = down
	wantStatus(t, e.do(http.MethodDelete, userPath(alexID), nil, withCookie(admin)), http.StatusNoContent)
	if n := e.count(`SELECT count(*) FROM pending_blob_deletes WHERE object_key IN (?, ?)`, live, trashed); n != 2 {
		t.Fatalf("%d of the user's objects queued, want 2", n)
	}
	if n := e.count(`SELECT count(*) FROM pending_blob_deletes WHERE object_key = ?`, other); n != 0 {
		t.Fatal("the admin's object is queued")
	}
	if down.deletes.Load() == 0 {
		t.Fatal("no delete was tried after the commit")
	}
}

// TestDeleteUserRefusedQueuesNothing: a refused delete (the last admin)
// queues none of the objects: the queue is in the user's transaction.
func TestDeleteUserRefusedQueuesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	admin := e.setupAdmin()
	adminID := int64(e.count(`SELECT id FROM users WHERE username = 'admin'`))
	e.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key)
		SELECT 'o1', id, 'c.txt', 0, 4, '33333333-3333-4333-8333-333333333333' FROM spaces WHERE owner_id = ?`, adminID)
	rec := e.do(http.MethodDelete, userPath(adminID), nil, withCookie(admin))
	if rec.Code == http.StatusNoContent {
		t.Fatal("the last admin was deleted")
	}
	if n := e.count(`SELECT count(*) FROM pending_blob_deletes`); n != 0 {
		t.Fatalf("%d objects queued by a refused delete, want 0", n)
	}
}
