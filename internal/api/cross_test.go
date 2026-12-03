package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// restartIndex forgets the in-memory index of unfinished uploads, as a restart does.
func (u *uploadEnv) restartIndex() {
	u.srv.uploads.mu.Lock()
	u.srv.uploads.pending, u.srv.uploads.loaded = nil, false
	u.srv.uploads.mu.Unlock()
}

func (u *uploadEnv) indexSnapshot() (total, owned int) {
	u.srv.uploads.mu.Lock()
	defer u.srv.uploads.mu.Unlock()
	p, err := u.srv.pendingLocked()
	if err != nil {
		u.t.Fatal(err)
	}
	return len(p), countOwned(p, u.alex.ID)
}

// Crossing 9 x 11/12: a finish that failed leaves a complete upload; the
// user is then disabled or deleted; the retried finish makes no node and the
// upload does not stay.
func TestCrossLeftoverFinishAfterUserDisabledOrDeleted(t *testing.T) {
	for _, how := range []string{"disabled", "deleted"} {
		t.Run(how, func(t *testing.T) {
			u := newUploadEnv(t)
			u.srv.storage = &flakyStorage{Storage: u.srv.storage, fails: 1}
			loc := u.mustCreate(u.alexC, 5, u.alexMeta("left.txt"))
			wantError(t, u.patch(u.alexC, loc, 0, "left!"), http.StatusInternalServerError, "internal")
			if len(filesIn(t, u.srv.uploadDir)) == 0 {
				t.Fatal("the failed finish did not keep the upload")
			}
			id := strings.TrimPrefix(loc, uploadBasePath)
			if how == "disabled" {
				u.exec(`UPDATE users SET disabled = 1 WHERE id = ?`, u.alex.ID)
				// Through HTTP the disabled user has no session any more.
				t.Logf("HEAD by the disabled user: %d", u.head(u.alexC, loc).Code)
				// A finish that still holds the old session (retry in flight).
				info, err := u.srv.uploadInfo(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
				_, err = u.srv.completeUpload(t.Context(), &session{user: u.alex}, info)
				var ae *apiError
				if !errors.As(err, &ae) || ae.status != http.StatusForbidden {
					t.Fatalf("completeUpload error = %v, want 403", err)
				}
			} else {
				wantStatus(t, u.do(http.MethodDelete, userPath(u.alex.ID), nil, withCookie(u.adminC)), http.StatusNoContent)
			}
			if n := u.count(`SELECT count(*) FROM nodes WHERE NOT is_dir`); n != 0 {
				t.Errorf("%d file nodes, want 0", n)
			}
			if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
				t.Errorf("upload kept: %v", left)
			}
			if left := filesIn(t, u.blobDir); len(left) != 0 {
				t.Errorf("storage holds %v", left)
			}
		})
	}
}

// Crossing 16 x 12: the in-memory index after a user deletion and after a restart.
func TestCrossIndexAfterUserDeletionAndRestart(t *testing.T) {
	u := newUploadEnv(t)
	u.mustCreate(u.alexC, 60, u.alexMeta("a.bin"))
	u.mustCreate(u.adminC, 5, tusMeta("spaceId", fmt.Sprint(u.adminSpace), "filename", "adm.bin"))
	u.restartIndex() // restart, then delete: the rebuilt index must drop them
	wantStatus(t, u.do(http.MethodDelete, userPath(u.alex.ID), nil, withCookie(u.adminC)), http.StatusNoContent)
	if total, owned := u.indexSnapshot(); total != 1 || owned != 0 {
		t.Errorf("index after delete: total %d owned %d, want 1 and 0", total, owned)
	}
	u.restartIndex() // restart after the deletion: nothing comes back
	if total, owned := u.indexSnapshot(); total != 1 || owned != 0 {
		t.Errorf("index after restart: total %d owned %d, want 1 and 0", total, owned)
	}
}

// Crossing 9 x 4: finishes retrying on a busy database while PurgeTrash runs
// per item on the same space.
func TestCrossFinishRetryDuringPurge(t *testing.T) {
	u := newUploadEnv(t)
	u.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('work', ?, NULL, 'work', 1)`, u.alexSpace)
	var keys []string
	for i := range 30 {
		id := fmt.Sprintf("t%d", i)
		keys = append(keys, u.addFile(id, u.alexSpace, "", id+".txt", "x"))
	}
	u.exec(`UPDATE nodes SET deleted_at = 1, trash_batch = 'b' WHERE id LIKE 't%'`)
	var locs []string
	for i := range 4 {
		locs = append(locs, u.mustCreate(u.alexC, 4, u.alexMeta(fmt.Sprintf("up%d.txt", i), "parentId", "work")))
	}
	conn, err := u.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close() //nolint:errcheck // test
	if _, err := conn.ExecContext(t.Context(), `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	recs := make([]*httptest.ResponseRecorder, len(locs))
	var wg sync.WaitGroup
	for i, loc := range locs {
		wg.Add(1)
		go func() { defer wg.Done(); recs[i] = u.patch(u.alexC, loc, 0, "data") }()
	}
	wg.Add(1)
	go func() { defer wg.Done(); u.srv.PurgeTrash(t.Context(), time.Hour) }()
	time.Sleep(6 * time.Second)
	_, _ = conn.ExecContext(t.Context(), `ROLLBACK`)
	wg.Wait()
	for i, rec := range recs {
		if rec.Code != http.StatusNoContent {
			t.Errorf("upload %d finished with %d: %s", i, rec.Code, rec.Body.String())
		}
	}
	trashed := u.count(`SELECT count(*) FROM nodes WHERE deleted_at IS NOT NULL`)
	t.Logf("trashed items left after the purge that ran under the lock: %d of 30", trashed)
	u.srv.PurgeTrash(t.Context(), time.Hour) // the next tick
	if n := u.count(`SELECT count(*) FROM nodes WHERE deleted_at IS NOT NULL`); n != 0 {
		t.Errorf("%d trashed items after the second purge", n)
	}
	if n := u.count(`SELECT count(*) FROM nodes WHERE parent_id = 'work' AND NOT is_dir`); n != 4 {
		t.Errorf("%d uploaded nodes, want 4", n)
	}
	for _, k := range keys {
		if !u.blobGone(k) {
			t.Errorf("blob %s of a purged node is still there", k)
		}
	}
	if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
		t.Errorf("upload folder holds %v", left)
	}
	if left := filesIn(t, u.blobDir); len(left) != 4 {
		t.Errorf("storage holds %d blobs, want 4", len(left))
	}
}

// Crossing 18 x 9: the database is closed while a finish is retrying on a
// busy database (what a shutdown whose wait ran out does): no node, no
// orphan blob, and the complete upload stays for the next start.
func TestCrossShutdownDuringFinishRetry(t *testing.T) {
	u := newUploadEnv(t)
	loc := u.mustCreate(u.alexC, 4, u.alexMeta("late.txt"))
	conn, err := u.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	var rec *httptest.ResponseRecorder
	done := make(chan struct{})
	go func() { defer close(done); rec = u.patch(u.alexC, loc, 0, "late") }()
	time.Sleep(5100 * time.Millisecond) // just after busy_timeout (5 s): the finish sleeps before its next try
	closed := make(chan struct{})
	go func() { defer close(closed); _ = u.db.Close() }()
	time.Sleep(300 * time.Millisecond)
	_, _ = conn.ExecContext(t.Context(), `ROLLBACK`)
	_ = conn.Close()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the finish never returned after the database closed")
	}
	<-closed
	t.Logf("PATCH answered %d", rec.Code)
	if rec.Code == http.StatusNoContent {
		t.Error("the finish claims success on a closed database")
	}
	if left := filesIn(t, u.blobDir); len(left) != 0 {
		t.Errorf("orphan blobs: %v", left)
	}
	if len(filesIn(t, u.srv.uploadDir)) == 0 {
		t.Error("the complete upload was dropped: the client cannot finish it after the restart")
	}
}

// The index must keep what it holds between two uses: a creation registered
// but not yet on disk (tusd writes it after the hook) still counts.
func TestCrossIndexKeepsCreatingUploads(t *testing.T) {
	u := newUploadEnv(t)
	if err := os.MkdirAll(u.srv.uploadDir, 0o750); err != nil {
		t.Fatal(err)
	}
	slot := &createSlot{}
	if err := u.srv.registerUpload(t.Context(), slot, u.alex.ID, u.alex.ID, 50); err != nil {
		t.Fatal(err)
	}
	u.srv.uploads.mu.Lock()
	defer u.srv.uploads.mu.Unlock()
	for range 2 {
		p, err := u.srv.pendingLocked()
		if err != nil {
			t.Fatal(err)
		}
		if p[slot.id] == nil || !p[slot.id].creating {
			t.Fatalf("the creation in progress left the index: %v", p)
		}
	}
}
