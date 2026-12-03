package api

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

// smallChunks makes the chunks of purge_chunks.go small for a test; the
// tests that call it are not parallel (they change a package variable).
func smallChunks(t *testing.T, n int) {
	t.Helper()
	old, oldYield := purgeChunk, purgeYield
	purgeChunk, purgeYield = n, 0
	t.Cleanup(func() { purgeChunk, purgeYield = old, oldYield })
}

// fillTree adds n files in n/100 folders (d<prefix>0, ...) at the root of a
// space, in two statements.
func (f *filesEnv) fillTree(space int64, prefix string, n int) {
	f.t.Helper()
	dirs := (n + 99) / 100
	f.exec(`WITH RECURSIVE c(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM c WHERE i + 1 < ?)
		INSERT INTO nodes (id, space_id, name, is_dir) SELECT ? || 'd' || i, ?, 'Dossier ' || i, 1 FROM c`, dirs, prefix, space)
	f.exec(`WITH RECURSIVE c(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM c WHERE i + 1 < ?)
		INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size) SELECT ? || 'f' || i, ?, ? || 'd' || (i / 100), 'F' || i, 0, i FROM c`,
		n, prefix, space, prefix)
}

// poison makes the delete of one node fail, as a crash or a full disk
// would at the end of a big delete.
func (f *filesEnv) poison(id string) {
	f.t.Helper()
	f.exec(`CREATE TRIGGER poison BEFORE DELETE ON nodes WHEN OLD.id = '` + id + `' BEGIN SELECT RAISE(ABORT, 'poison'); END`)
}

func (f *filesEnv) unpoison() {
	f.t.Helper()
	f.exec(`DROP TRIGGER poison`)
}

// TestRemoveMountDeletesInChunks: the index of a big mounted space goes in
// short transactions, so a failure at the end leaves the earlier chunks
// committed (a single transaction would roll everything back and have held
// the write lock for the whole delete); the same request then finishes.
func TestRemoveMountDeletesInChunks(t *testing.T) {
	smallChunks(t, 50)
	f := newFilesTest(t)
	f.fillTree(f.mountedSpace, "m", 400)
	before := f.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, f.mountedSpace)
	f.poison("md0")
	path := "/api/v1/admin/storage/mounts/" + strconv.FormatInt(f.mountedSpace, 10)
	wantStatus(t, f.do(http.MethodDelete, path, map[string]string{"confirm": "Films"}, withCookie(f.adminC)), http.StatusInternalServerError)
	left := f.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, f.mountedSpace)
	if left >= before || left == 0 {
		t.Fatalf("nodes left after the failed removal = %d of %d, want some deleted and some left", left, before)
	}
	if f.count(`SELECT count(*) FROM spaces WHERE id = ?`, f.mountedSpace) != 1 {
		t.Fatal("the space went with a failed removal")
	}
	f.unpoison()
	wantStatus(t, f.do(http.MethodDelete, path, map[string]string{"confirm": "Films"}, withCookie(f.adminC)), http.StatusNoContent)
	if f.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, f.mountedSpace) != 0 ||
		f.count(`SELECT count(*) FROM spaces WHERE id = ?`, f.mountedSpace) != 0 {
		t.Fatal("the space or its nodes are left after the second removal")
	}
}

// TestDeleteUserDeletesInChunks: the same for the personal space of a
// deleted account, with its blobs queued chunk by chunk with their rows; a
// refused delete (the last admin) still deletes nothing.
func TestDeleteUserDeletesInChunks(t *testing.T) {
	smallChunks(t, 50)
	f := newFilesTest(t)
	f.fillTree(f.alexSpace, "a", 400)
	var keys []string
	for i := range 6 {
		keys = append(keys, f.addFile(fmt.Sprintf("blob%d", i), f.alexSpace, fmt.Sprintf("ad%d", i%4), fmt.Sprintf("blob%d.txt", i), "x"))
	}
	before := f.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, f.alexSpace)

	// Refused: nothing is deleted before the refusal.
	adminID := f.admin.ID
	f.fillTree(f.adminSpace, "z", 300)
	adminBefore := f.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, f.adminSpace)
	if rec := f.do(http.MethodDelete, userPath(adminID), nil, withCookie(f.adminC)); rec.Code == http.StatusNoContent {
		t.Fatal("the last admin was deleted")
	}
	if got := f.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, f.adminSpace); got != adminBefore {
		t.Fatalf("a refused delete removed %d nodes", adminBefore-got)
	}

	f.poison("ad0")
	wantStatus(t, f.do(http.MethodDelete, userPath(f.alex.ID), nil, withCookie(f.adminC)), http.StatusInternalServerError)
	left := f.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, f.alexSpace)
	if left >= before || left == 0 {
		t.Fatalf("nodes left after the failed delete = %d of %d, want some deleted and some left", left, before)
	}
	if f.count(`SELECT count(*) FROM users WHERE id = ?`, f.alex.ID) != 1 {
		t.Fatal("the account went with a failed delete")
	}
	f.unpoison()
	wantStatus(t, f.do(http.MethodDelete, userPath(f.alex.ID), nil, withCookie(f.adminC)), http.StatusNoContent)
	if f.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, f.alexSpace) != 0 ||
		f.count(`SELECT count(*) FROM users WHERE id = ?`, f.alex.ID) != 0 {
		t.Fatal("the account or its nodes are left after the second delete")
	}
	for _, k := range keys {
		if !f.blobGone(k) {
			t.Errorf("blob %s was not deleted", k)
		}
	}
	if n := f.count(`SELECT count(*) FROM pending_blob_deletes`); n != 0 {
		t.Errorf("%d blobs still queued", n)
	}
}

// TestDeleteTrashedFolderInChunks: a big trashed folder, deleted for good
// by the three routes (one item, empty the trash, the 30-day purge), goes
// in short transactions, the deepest nodes first; the item itself, at the
// end, still goes in one with its disk step.
func TestDeleteTrashedFolderInChunks(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(f *filesTest) int
	}{
		{"one item", func(f *filesTest) int {
			return f.do(http.MethodDelete, "/api/v1/trash/abig", nil, withCookie(f.alexC)).Code
		}},
		{"empty the trash", func(f *filesTest) int {
			return f.do(http.MethodDelete, "/api/v1/trash", nil, withCookie(f.alexC)).Code
		}},
		{"purge", func(f *filesTest) int {
			f.srv.PurgeTrash(f.t.Context(), -time.Hour)
			return http.StatusInternalServerError // no response: the log tells
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			smallChunks(t, 50)
			f := newFilesTest(t)
			f.addNode("abig", f.alexSpace, "", "Big", true)
			f.exec(`WITH RECURSIVE c(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM c WHERE i + 1 < 300)
				INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size) SELECT 'abig' || i, ?, 'abig', 'F' || i, 0, i FROM c`, f.alexSpace)
			key := f.addFile("ablob", f.alexSpace, "abig", "blob.txt", "x")
			wantStatus(t, f.do(http.MethodDelete, "/api/v1/nodes/abig", nil, withCookie(f.alexC)), http.StatusNoContent)
			before := f.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, f.alexSpace)
			f.poison("abig")
			tc.run(f)
			left := f.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, f.alexSpace)
			if left >= before || f.count(`SELECT count(*) FROM nodes WHERE id = 'abig'`) != 1 {
				t.Fatalf("nodes left after the failed delete = %d of %d, want the deepest deleted and the folder left", left, before)
			}
			f.unpoison()
			tc.run(f)
			if got := f.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, f.alexSpace); got != 0 {
				t.Fatalf("%d nodes left after the second delete", got)
			}
			if !f.blobGone(key) {
				t.Error("the blob was not deleted")
			}
		})
	}
}

// TestDeleteTrashedFolderRestoredMeanwhile: a folder restored between the
// listing of its subtree and a chunk loses nothing more.
func TestDeleteTrashedFolderStopsWhenRestored(t *testing.T) {
	smallChunks(t, 50)
	f := newFilesTest(t)
	f.addNode("abig", f.alexSpace, "", "Big", true)
	f.exec(`WITH RECURSIVE c(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM c WHERE i + 1 < 300)
		INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size) SELECT 'abig' || i, ?, 'abig', 'F' || i, 0, i FROM c`, f.alexSpace)
	// Not trashed: the root says it must not be deleted.
	keys, err := f.srv.shrinkTree(t.Context(), "abig", func(n store.Node) bool { return n.DeletedAt.Valid })
	if err != nil || len(keys) != 0 {
		t.Fatalf("shrinkTree = %v, %v", keys, err)
	}
	if got := f.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, f.alexSpace); got != 301 {
		t.Fatalf("%d nodes left, want 301: a node of a live folder was deleted", got)
	}
}

// TestRemoveMountDoesNotBlockWriters: while a big mounted space is removed,
// another write gets in between two chunks instead of waiting for the whole
// delete.
//
// The proof does not depend on the speed of the machine (a bound on the wait
// failed on a loaded runner, 3.6 s for 2 s, while the guard was intact). It
// reads the committed state of the space around each write: a delete in one
// transaction shows only the full space and the empty one, never a state in
// between, and holds the lock from the first to the last. So a write that
// starts and ends while the space is partly deleted got in between two
// chunks. Several of them, in different states, prove that the lock is let
// go after each chunk (purgeChunk) with a pause (purgeYield). A write that
// fails (busy_timeout) still fails the test.
// ORRBY_V02_NODES=100000 for the measure of the issue (6 s in one
// transaction, longer than busy_timeout: the write failed with SQLITE_BUSY).
func TestRemoveMountDoesNotBlockWriters(t *testing.T) {
	n := 3000
	if s := os.Getenv("ORRBY_V02_NODES"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 100 {
			t.Fatalf("ORRBY_V02_NODES=%q: want a number of at least 100", s)
		}
		n = v
	}
	smallChunks(t, 500)
	// Longer than the longest back-off of a waiting writer (100 ms), so that
	// a write meets an open lock in each pause whatever the phase of its
	// retries: the test is about the lock being let go, not about this phase.
	purgeYield = 200 * time.Millisecond
	if n >= 50000 {
		purgeChunk = 5000
	}
	f := newFilesTest(t)
	f.fillTree(f.mountedSpace, "m", n)
	path := "/api/v1/admin/storage/mounts/" + strconv.FormatInt(f.mountedSpace, 10)
	count := func() int64 {
		var c int64
		if err := f.db.QueryRowContext(t.Context(), `SELECT count(*) FROM nodes WHERE space_id = ?`, f.mountedSpace).Scan(&c); err != nil {
			t.Errorf("count the nodes: %v", err)
		}
		return c
	}
	full := count()

	var wg sync.WaitGroup
	var rec int
	wg.Go(func() {
		rec = f.do(http.MethodDelete, path, map[string]string{"confirm": "Films"}, withCookie(f.adminC)).Code
	})
	var worst time.Duration
	var writes int
	var failed error
	between := map[int64]bool{} // states in which a write started and ended
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
loop:
	for {
		select {
		case <-done:
			break loop
		default:
		}
		before := count()
		start := time.Now()
		_, err := f.db.ExecContext(t.Context(), `UPDATE users SET username = username WHERE id = ?`, f.alex.ID)
		if d := time.Since(start); d > worst {
			worst = d
		}
		if err != nil {
			failed = err
			break loop
		}
		writes++
		if after := count(); before > 0 && before < full && after > 0 && after < full {
			between[after] = true
		}
		time.Sleep(time.Millisecond)
	}
	wg.Wait()
	if failed != nil {
		t.Fatalf("a write failed during the removal: %v", failed)
	}
	if rec != http.StatusNoContent {
		t.Fatalf("removal = %d, want 204", rec)
	}
	t.Logf("removal of %d nodes: %d writes meanwhile, %d states with a write between two chunks, the longest waited %v", full, writes, len(between), worst)
	if len(between) < 2 {
		t.Errorf("writes got in between chunks in %d states, want at least 2: the removal holds the write lock for its whole length", len(between))
	}
}
