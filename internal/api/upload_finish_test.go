package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tusd "github.com/tus/tusd/v2/pkg/handler"

	"github.com/quelquun667/orrby/internal/storage"
)

// gatedStorage holds every Put until release is closed; started is closed
// when the first Put begins, after onPut ran.
type gatedStorage struct {
	storage.Storage
	onPut   func(key string)
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func newGated(s storage.Storage) *gatedStorage {
	return &gatedStorage{Storage: s, started: make(chan struct{}), release: make(chan struct{})}
}

func (g *gatedStorage) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	if g.onPut != nil {
		g.onPut(key)
	}
	g.once.Do(func() { close(g.started) })
	select {
	case <-g.release:
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	return g.Storage.Put(ctx, key, r)
}

// slowStorage reads the file one byte every step before storing it: a slow
// line that keeps moving.
type slowStorage struct {
	storage.Storage
	step time.Duration
}

func (s *slowStorage) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	var buf bytes.Buffer
	b := make([]byte, 1)
	for {
		n, err := r.Read(b)
		buf.Write(b[:n])
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, err
		}
		select {
		case <-time.After(s.step):
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return s.Storage.Put(ctx, key, &buf)
}

// stuckStorage reads nothing and waits, like S3 that stopped answering.
type stuckStorage struct {
	storage.Storage
	puts atomic.Int32
}

func (s *stuckStorage) Put(ctx context.Context, _ string, _ io.Reader) (int64, error) {
	s.puts.Add(1)
	<-ctx.Done()
	return 0, ctx.Err()
}

// shortStorage stores the file but reports one byte less.
type shortStorage struct{ storage.Storage }

func (s shortStorage) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	n, err := s.Storage.Put(ctx, key, r)
	return n - 1, err
}

// downDeletes fails every Delete like S3 that does not answer. With hold
// set, each Delete first waits until hold is closed, like S3 retrying for
// minutes; with returned set, it sends there as it returns, so a test can
// wait for a delete that runs behind a request instead of sleeping.
type downDeletes struct {
	storage.Storage
	deletes  atomic.Int32
	hold     chan struct{}
	returned chan struct{} // buffered
}

func (d *downDeletes) Delete(context.Context, string) error {
	d.deletes.Add(1)
	if d.hold != nil {
		<-d.hold
	}
	if d.returned != nil {
		d.returned <- struct{}{}
	}
	return &storage.S3Error{Op: "delete", Reason: storage.S3ReasonRefused, Detail: "connection refused"}
}

func (u *uploadEnv) nodeCount() int {
	u.t.Helper()
	return u.count(`SELECT count(*) FROM nodes WHERE NOT is_dir`)
}

// cleanOnce runs one pass of the hourly cleanup.
func (u *uploadEnv) cleanOnce() {
	u.t.Helper()
	u.srv.cleanUploads(u.t.Context(), 24*time.Hour)
}

// TestFinishedUploadAnswersLikeTheFinish (decision 1): once an upload became
// a node, its HEAD and its last PATCH, sent again by a client that lost the
// answer, get the finish's answer instead of 404; nobody else learns of it.
func TestFinishedUploadAnswersLikeTheFinish(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	loc := u.mustCreate(u.alexC, 5, u.alexMeta("done.txt"))
	rec := u.patch(u.alexC, loc, 0, "done!")
	wantStatus(t, rec, http.StatusNoContent)
	id := rec.Header().Get(headerNodeID)
	u.wantNode(id, "done.txt", "done!", "text/plain")

	rec = u.head(u.alexC, loc)
	wantStatus(t, rec, http.StatusOK)
	h := rec.Header()
	if h.Get("Upload-Offset") != "5" || h.Get("Upload-Length") != "5" || h.Get(headerNodeID) != id || h.Get("Tus-Resumable") != "1.0.0" {
		t.Errorf("HEAD of a finished upload: headers %v", h)
	}
	rec = u.patch(u.alexC, loc, 5, "")
	wantStatus(t, rec, http.StatusNoContent)
	if rec.Header().Get(headerNodeID) != id || rec.Header().Get("Upload-Offset") != "5" {
		t.Errorf("last PATCH again: headers %v", rec.Header())
	}
	wantError(t, u.patch(u.alexC, loc, 2, "ne!"), http.StatusConflict, "conflict")
	wantError(t, u.head(u.adminC, loc), http.StatusNotFound, "not_found")
	wantError(t, u.do(http.MethodDelete, loc, nil, tusOpts(u.alexC)...), http.StatusNotFound, "not_found")
	if n := u.nodeCount(); n != 1 {
		t.Errorf("%d file nodes, want 1", n)
	}
}

// TestFinishedUploadAfterCrash (decision 1): Orrby stopped after the node's
// commit, before deleting the upload. The next HEAD answers the same node
// without making a second one; the cleanup deletes such an upload too.
func TestFinishedUploadAfterCrash(t *testing.T) {
	for _, via := range []string{"head", "cleanup"} {
		t.Run(via, func(t *testing.T) {
			u := newUploadEnv(t)
			loc := u.mustCreate(u.alexC, 4, u.alexMeta("crash.txt"))
			// The bytes arrive, then the finish runs without its last step.
			info := u.writeWhole(loc, "data")
			node, err := u.srv.storeUpload(t.Context(), &session{user: u.alex}, info)
			if err != nil {
				t.Fatal(err)
			}
			u.restart(u.srv.storage)
			if via == "head" {
				rec := u.head(u.alexC, loc)
				wantStatus(t, rec, http.StatusOK)
				if got := rec.Header().Get(headerNodeID); got != node.ID {
					t.Fatalf("HEAD node = %q, want %q", got, node.ID)
				}
			} else {
				u.cleanOnce()
				if left := filesIn(t, u.srv.uploadDir); len(left) != 0 {
					t.Fatalf("the cleanup kept a finished upload: %v", left)
				}
				wantStatus(t, u.head(u.alexC, loc), http.StatusOK)
			}
			u.wantNode(node.ID, "crash.txt", "data", "text/plain")
			if n := u.nodeCount(); n != 1 {
				t.Errorf("%d file nodes, want 1", n)
			}
		})
	}
}

// writeWhole writes every byte of the upload at loc through tusd's store,
// without the finish hook, and returns its info.
func (u *uploadEnv) writeWhole(loc, data string) tusd.FileInfo {
	u.t.Helper()
	id := strings.TrimPrefix(loc, uploadBasePath)
	up, err := u.srv.uploadStore().GetUpload(u.t.Context(), id)
	if err != nil {
		u.t.Fatal(err)
	}
	if _, err := up.WriteChunk(u.t.Context(), 0, strings.NewReader(data)); err != nil {
		u.t.Fatal(err)
	}
	info, err := up.GetInfo(u.t.Context())
	if err != nil {
		u.t.Fatal(err)
	}
	return info
}

// TestFinishedUploadsForgottenAfterAWeek (decision 1): the cleanup forgets a
// finished upload 7 days after its finish. Where the date lies: a client
// that comes back after that is told 404, and would send the file again.
func TestFinishedUploadsForgottenAfterAWeek(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	loc := u.mustCreate(u.alexC, 3, u.alexMeta("week.txt"))
	wantStatus(t, u.patch(u.alexC, loc, 0, "abc"), http.StatusNoContent)
	// The finish moves back in time (moving the clock would end the session).
	age := func(d time.Duration) { u.exec(`UPDATE finished_uploads SET finished_at = ?`, u.clock.Add(-d).Unix()) }
	age(finishedUploadRetention)
	u.cleanOnce()
	wantStatus(t, u.head(u.alexC, loc), http.StatusOK)
	age(finishedUploadRetention + time.Second)
	u.cleanOnce()
	wantError(t, u.head(u.alexC, loc), http.StatusNotFound, "not_found")
}

// TestFinishInProgress (decisions 1 and 4): while the file goes to the
// storage, HEAD answers 503 busy with Retry-After 5 at once, and the upload
// counts in the quota, however long ago its last byte arrived.
func TestFinishInProgress(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	u.exec(`UPDATE users SET quota_bytes = 100 WHERE id = ?`, u.alex.ID)
	gated := newGated(u.srv.storage)
	u.srv.storage = gated
	loc := u.mustCreate(u.alexC, 60, u.alexMeta("big.bin"))
	content := strings.Repeat("x", 60)
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- u.patch(u.alexC, loc, 0, content) }()
	<-gated.started
	u.setUploadTimes(loc, u.clock.Add(-3*time.Hour), u.clock.Add(-2*time.Hour))
	start := time.Now()
	rec := u.head(u.alexC, loc)
	wantError(t, rec, http.StatusServiceUnavailable, "busy")
	if rec.Header().Get("Retry-After") != "5" || time.Since(start) > 2*time.Second {
		t.Errorf("HEAD while finishing: Retry-After %q after %v", rec.Header().Get("Retry-After"), time.Since(start))
	}
	wantError(t, u.create(u.alexC, 41, u.alexMeta("more.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	close(gated.release)
	rec = <-done
	wantStatus(t, rec, http.StatusNoContent)
	u.wantNode(rec.Header().Get(headerNodeID), "big.bin", content, "text/plain")
}

// TestCompleteUploadKeepsCounting (decision 4): every byte arrived but S3 is
// down for hours. The upload keeps counting in the quota after
// reserve.ActiveFor (where the window lied: a second big upload got in).
func TestCompleteUploadKeepsCounting(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	u.exec(`UPDATE users SET quota_bytes = 100 WHERE id = ?`, u.alex.ID)
	working := u.srv.storage
	u.srv.storage = &downStorage{Storage: working}
	loc := u.mustCreate(u.alexC, 60, u.alexMeta("waiting.bin"))
	wantError(t, u.patch(u.alexC, loc, 0, strings.Repeat("y", 60)), http.StatusServiceUnavailable, "storage_unavailable")
	u.setUploadTimes(loc, u.clock.Add(-5*time.Hour), u.clock.Add(-4*time.Hour))
	wantError(t, u.create(u.alexC, 41, u.alexMeta("second.bin")), http.StatusRequestEntityTooLarge, "quota_exceeded")
	// An unfinished upload of the same age still stops counting.
	partial := u.mustCreate(u.alexC, 30, u.alexMeta("partial.bin"))
	wantStatus(t, u.patch(u.alexC, partial, 0, "12"), http.StatusNoContent)
	u.setUploadTimes(partial, u.clock.Add(-5*time.Hour), u.clock.Add(-4*time.Hour))
	u.mustCreate(u.alexC, 40, u.alexMeta("third.bin"))
}

// TestFinishPushesTheWriteDeadline (decision 1): the transfer to the
// storage outlasts the request's write deadline (twice tusd's network
// timeout after the last byte read); the finish pushes it back while the
// file moves, so the 204 reaches the client.
func TestFinishPushesTheWriteDeadline(t *testing.T) {
	u := newUploadEnv(t)
	u.srv.uploads.netTimeout = 100 * time.Millisecond
	u.h = u.srv.Handler(testFrontend)
	u.srv.storage = &slowStorage{Storage: u.srv.storage, step: 150 * time.Millisecond}
	loc := u.mustCreate(u.alexC, 6, u.alexMeta("late.txt"))
	ts := httptest.NewServer(u.h)
	defer ts.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, ts.URL+loc, strings.NewReader("abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", ts.URL)
	req.Header.Set("Tus-Resumable", "1.0.0")
	req.Header.Set("Content-Type", "application/offset+octet-stream")
	req.Header.Set("Upload-Offset", "0")
	req.AddCookie(u.alexC)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("PATCH whose finish takes 0.9 s: %v", err)
	}
	defer resp.Body.Close() //nolint:errcheck // test
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PATCH status = %d", resp.StatusCode)
	}
	u.wantNode(resp.Header.Get(headerNodeID), "late.txt", "abcdef", "text/plain")
}

// TestTransferStallIsCancelled (decision 2): a transfer that reads nothing
// for the idle time is cancelled (503, the upload kept), while a slow one
// that keeps reading, longer in total than the idle time, finishes: a total
// timeout lied for a big file on a slow line.
func TestTransferStallIsCancelled(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	u.srv.uploads.finishIdle = 300 * time.Millisecond
	working := u.srv.storage
	stuck := &stuckStorage{Storage: working}
	u.srv.storage = stuck
	loc := u.mustCreate(u.alexC, 8, u.alexMeta("stuck.txt"))
	start := time.Now()
	wantError(t, u.patch(u.alexC, loc, 0, "12345678"), http.StatusServiceUnavailable, "storage_unavailable")
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("a stalled transfer was cancelled after %v", d)
	}
	if n := u.nodeCount(); n != 0 {
		t.Fatalf("%d file nodes after a stalled transfer", n)
	}
	u.srv.storage = &slowStorage{Storage: working, step: 100 * time.Millisecond}
	rec := u.head(u.alexC, loc) // 8 bytes, 0.8 s in all, never 0.3 s idle
	wantStatus(t, rec, http.StatusOK)
	u.wantNode(rec.Header().Get(headerNodeID), "stuck.txt", "12345678", "text/plain")
}

// TestWatchProgress: progress calls spaced well inside the idle time keep the
// transfer alive for longer than the idle time, then silence cancels it. The
// steps are a tenth of the idle time, so that a loaded machine has to stretch
// one by a factor of ten to fail the first half; if it does (a measured gap
// reached the idle time, the premise is gone) the test is skipped rather than
// failed, as the code is then right to cancel.
func TestWatchProgress(t *testing.T) {
	t.Parallel()
	const idle, step = time.Second, 100 * time.Millisecond
	var pushes atomic.Int32
	ctx, progress, stop := watchProgress(t.Context(), idle, time.Second, func(time.Duration) { pushes.Add(1) })
	defer stop()
	last := time.Now()
	for range 12 { // 1.2 s in all, longer than the idle time
		time.Sleep(step)
		if gap := time.Since(last); gap >= idle {
			t.Skipf("the machine was too slow for the test: %v between two progress calls (idle time %v)", gap, idle)
		}
		if ctx.Err() != nil {
			t.Fatalf("cancelled while progressing: %v", context.Cause(ctx))
		}
		progress()
		last = time.Now()
	}
	<-ctx.Done()
	if !errors.Is(context.Cause(ctx), errTransferStalled) || !errors.Is(context.Cause(ctx), storage.ErrUnavailable) {
		t.Errorf("cause = %v, want errTransferStalled (storage unavailable)", context.Cause(ctx))
	}
	stop()
	stop()
	if pushes.Load() < 1 {
		t.Error("the deadlines were never pushed")
	}
}

// TestEmptyTrashDoesNotWaitForTheStorage (decision 3a): S3 does not answer
// while the trash is emptied. The answer comes while the storage still
// holds the delete, the objects are queued with their nodes' delete, the
// cleanup stops at the first failure, and deletes them once S3 is back.
//
// The storage holds its delete until the test lets it go, rather than for a
// fixed time: with a delay of 2 s and a limit of 1.8 s for the answer, a slow
// runner under -race once took 1.84 s without waiting for the storage. A
// request that waited would never answer here; 30 s is only the bound after
// which the test gives up.
func TestEmptyTrashDoesNotWaitForTheStorage(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	working := u.srv.storage
	var keys []string
	for i, name := range []string{"a.txt", "b.txt", "c.txt"} {
		keys = append(keys, u.addFile("n"+string(rune('1'+i)), u.alexSpace, "", name, "content"))
	}
	u.exec(`UPDATE nodes SET deleted_at = ?, trash_batch = 'b1' WHERE NOT is_dir`, u.clock.Add(-time.Hour).Unix())
	down := &downDeletes{Storage: working, hold: make(chan struct{}), returned: make(chan struct{}, 8)}
	u.srv.storage = down
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() { answered <- u.do(http.MethodDelete, "/api/v1/trash", nil, withCookie(u.alexC)) }()
	select {
	case rec := <-answered:
		wantStatus(t, rec, http.StatusNoContent)
	case <-time.After(30 * time.Second):
		close(down.hold)
		t.Fatal("emptying the trash waits for the storage")
	}
	if n := u.nodeCount(); n != 0 {
		t.Fatalf("%d file nodes left", n)
	}
	if n := u.count(`SELECT count(*) FROM pending_blob_deletes`); n != 3 {
		t.Fatalf("%d pending deletes, want 3", n)
	}
	close(down.hold) // S3 answers at last, with a failure
	select {
	case <-down.returned:
	case <-time.After(30 * time.Second):
		t.Fatal("no delete was tried behind the answer")
	}
	down.deletes.Store(0)
	u.cleanOnce()
	if n := down.deletes.Load(); n != 1 {
		t.Errorf("the cleanup tried %d deletes while S3 is down, want 1 (it stops at the first)", n)
	}
	u.srv.storage = working
	u.cleanOnce()
	for _, k := range keys {
		if !u.blobGone(k) {
			t.Errorf("object %s still stored", k)
		}
	}
	if n := u.count(`SELECT count(*) FROM pending_blob_deletes`); n != 0 {
		t.Errorf("%d pending deletes after the cleanup, want 0", n)
	}
}

// TestPendingDeleteKeepsAnObjectInUse: a queued key that a node points to is
// not deleted, whatever queued it.
func TestPendingDeleteKeepsAnObjectInUse(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	key := u.addFile("live", u.alexSpace, "", "live.txt", "keep me")
	u.exec(`INSERT INTO pending_blob_deletes (object_key, since) VALUES (?, 0)`, key)
	u.cleanOnce()
	if u.blobGone(key) {
		t.Fatal("an object a node points to was deleted")
	}
	if n := u.count(`SELECT count(*) FROM pending_blob_deletes`); n != 0 {
		t.Errorf("%d pending deletes, want 0", n)
	}
}

// TestAbandonedIntentIsDeleted (decision 3b): Orrby stopped after the
// object was stored, before the node. The cleanup at start deletes the
// object, however recent the intent; an intent whose finish runs is kept,
// however old (the age lies, the running finish does not).
func TestAbandonedIntentIsDeleted(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	orphan := u.addFile("tmp", u.alexSpace, "", "tmp.txt", "orphan")
	u.exec(`DELETE FROM nodes WHERE id = 'tmp'`)
	running := u.addFile("tmp2", u.alexSpace, "", "tmp2.txt", "running")
	u.exec(`DELETE FROM nodes WHERE id = 'tmp2'`)
	u.exec(`INSERT INTO upload_intents (object_key, upload_id, since) VALUES (?, 'x', ?), (?, 'y', ?)`,
		orphan, u.clock.Unix(), running, u.clock.Add(-30*24*time.Hour).Unix())
	u.srv.uploads.mu.Lock()
	u.srv.uploads.storing = map[string]bool{running: true}
	u.srv.uploads.mu.Unlock()
	u.cleanOnce()
	if !u.blobGone(orphan) {
		t.Error("the object of an abandoned intent is still stored")
	}
	if u.blobGone(running) {
		t.Error("the object of a running finish was deleted")
	}
	if n := u.count(`SELECT count(*) FROM upload_intents`); n != 1 {
		t.Errorf("%d intents left, want 1 (the running one)", n)
	}
}

// TestFinishWhoseIntentWasTaken (decision 3b): the cleanup takes the intent
// while the file is being sent (a second Orrby on the same database, which
// is not supported). The finish creates no node pointing to an object about
// to go; the upload is kept and finishes again under a new key.
func TestFinishWhoseIntentWasTaken(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	gated := newGated(u.srv.storage)
	var first string
	gated.onPut = func(key string) {
		if first == "" {
			first = key
			if err := intentToPendingDelete(context.Background(), u.srv.q, key, u.clock); err != nil {
				t.Error(err)
			}
		}
	}
	close(gated.release)
	u.srv.storage = gated
	loc := u.mustCreate(u.alexC, 5, u.alexMeta("taken.txt"))
	wantError(t, u.patch(u.alexC, loc, 0, "taken"), http.StatusInternalServerError, "internal")
	if n := u.nodeCount(); n != 0 {
		t.Fatalf("%d file nodes, want 0", n)
	}
	rec := u.head(u.alexC, loc)
	wantStatus(t, rec, http.StatusOK)
	u.wantNode(rec.Header().Get(headerNodeID), "taken.txt", "taken", "text/plain")
	u.cleanOnce()
	if !u.blobGone(first) {
		t.Error("the object of the first try is still stored")
	}
}

// TestUploadBytesRefusedWhileStorageNotReady (decision 5): with the S3 keys
// unreadable, a PATCH is refused before any byte is written, while HEAD and
// DELETE still work.
func TestUploadBytesRefusedWhileStorageNotReady(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	loc := u.mustCreate(u.alexC, 6, u.alexMeta("later.txt"))
	st := storage.Status{Kind: storage.KindS3, State: storage.StateKeysMissing}
	u.srv.storage = storage.NewHolder(u.srv.storage, st)
	wantError(t, u.patch(u.alexC, loc, 0, "abcdef"), http.StatusServiceUnavailable, "storage_unavailable")
	wantError(t, u.create(u.alexC, 5, u.alexMeta("new.txt")), http.StatusServiceUnavailable, "storage_unavailable")
	rec := u.head(u.alexC, loc)
	wantStatus(t, rec, http.StatusOK)
	if rec.Header().Get("Upload-Offset") != "0" {
		t.Errorf("HEAD Upload-Offset = %q, want 0", rec.Header().Get("Upload-Offset"))
	}
	wantStatus(t, u.do(http.MethodDelete, loc, nil, tusOpts(u.alexC)...), http.StatusNoContent)
}

// TestFinishChecksTheStoredSize (M17): a storage that reports another size
// than the upload's makes no node, and the object it kept is deleted.
func TestFinishChecksTheStoredSize(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	working := u.srv.storage
	u.srv.storage = shortStorage{working}
	loc := u.mustCreate(u.alexC, 4, u.alexMeta("short.txt"))
	wantError(t, u.patch(u.alexC, loc, 0, "abcd"), http.StatusInternalServerError, "internal")
	if n := u.nodeCount(); n != 0 {
		t.Fatalf("%d file nodes after a short store", n)
	}
	if left := filesIn(t, u.blobDir); len(left) != 0 {
		t.Errorf("storage holds %v after a short store", left)
	}
	u.srv.storage = working
	rec := u.head(u.alexC, loc)
	wantStatus(t, rec, http.StatusOK)
	u.wantNode(rec.Header().Get(headerNodeID), "short.txt", "abcd", "text/plain")
}

// TestLeftoverFinishStorageDown (M20): a HEAD that finishes again while S3
// is down answers 503 storage_unavailable with a Retry-After, and keeps the
// upload.
func TestLeftoverFinishStorageDown(t *testing.T) {
	t.Parallel()
	u := newUploadEnv(t)
	working := u.srv.storage
	u.srv.storage = &downStorage{Storage: working}
	loc := u.mustCreate(u.alexC, 3, u.alexMeta("down.txt"))
	wantError(t, u.patch(u.alexC, loc, 0, "abc"), http.StatusServiceUnavailable, "storage_unavailable")
	rec := u.head(u.alexC, loc)
	wantError(t, rec, http.StatusServiceUnavailable, "storage_unavailable")
	if rec.Header().Get("Retry-After") != storageRetryAfter {
		t.Errorf("Retry-After = %q, want %s", rec.Header().Get("Retry-After"), storageRetryAfter)
	}
	u.srv.storage = working
	wantStatus(t, u.head(u.alexC, loc), http.StatusOK)
}
