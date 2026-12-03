package api

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// The version history's retention on a real local storage (issue #201):
// the objects a version names are kept by every path, and every path that
// forgets a version deletes its object after its commit.

type keepEnv struct {
	*sweepEnv
	// st is the storage under test: the local one of sweepEnv, or S3.
	st storage.Storage
	s3 bool
	n  int
}

func newKeepEnv(t *testing.T) *keepEnv {
	t.Helper()
	e := &keepEnv{sweepEnv: newSweepEnv(t)}
	e.st = e.sweepEnv.st
	e.clock = time.Now().Truncate(time.Second)
	e.enable()
	return e
}

// newKeepEnvS3 is newKeepEnv on the test MinIO (ORRBY_TEST_S3_ENDPOINT),
// skipped without it. S3 dates cannot be set: the clock is two days ahead,
// so that every object looks old to the sweep.
func newKeepEnvS3(t *testing.T) *keepEnv {
	t.Helper()
	endpoint := os.Getenv("ORRBY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("ORRBY_TEST_S3_ENDPOINT is not set: no S3 service to test against")
	}
	cfg := storage.S3Config{
		Endpoint: endpoint, Bucket: "orrby-history-" + fmt.Sprint(time.Now().UnixNano()), Prefix: "orrby/", PathStyle: true,
		AccessKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_ACCESS_KEY")),
		SecretKey: secrets.NewValue(os.Getenv("ORRBY_TEST_S3_SECRET_KEY")),
	}
	s3, err := storage.NewS3(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := makeBucket(t, cfg); err != nil {
		t.Fatal(err)
	}
	e := &keepEnv{sweepEnv: newSweepEnv(t), st: s3, s3: true}
	h := storage.NewHolder(s3, storage.Status{Kind: storage.KindS3, State: storage.StateReady})
	e.srv.storage, e.srv.blobs = h, h
	e.clock = time.Now().Add(48 * time.Hour).Truncate(time.Second)
	e.enable()
	return e
}

func (e *keepEnv) enable() {
	e.t.Helper()
	if err := e.srv.History().Enable(e.t.Context(), addon.HistorySettings{Retention: 30 * 24 * time.Hour}); err != nil {
		e.t.Fatalf("Enable() error = %v", err)
	}
}

// object stores a new object, two days old for the sweep.
func (e *keepEnv) object() string {
	e.t.Helper()
	e.n++
	k := orphanKey(1000 + e.n)
	if !e.s3 {
		e.put(k, 48*time.Hour)
		return k
	}
	if _, err := e.st.Put(e.t.Context(), k, strings.NewReader("data")); err != nil {
		e.t.Fatal(err)
	}
	return k
}

func (e *keepEnv) stored(k string) bool {
	_, err := e.st.Stat(e.t.Context(), k)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		e.t.Fatalf("stat %s: %v", k, err)
	}
	return err == nil
}

func (e *keepEnv) wantKept(keys ...string) {
	e.t.Helper()
	for _, k := range keys {
		if !e.stored(k) {
			e.t.Errorf("object %s was deleted, want kept", k)
		}
	}
}

func (e *keepEnv) wantGone(keys ...string) {
	e.t.Helper()
	for _, k := range keys {
		if e.stored(k) {
			e.t.Errorf("object %s is still there, want deleted", k)
		}
	}
}

// file adds a file of space under parent ("" for the root), with a new
// object.
func (e *keepEnv) file(id string, space int64, parent string) string {
	e.t.Helper()
	k := e.object()
	var p any
	if parent != "" {
		p = parent
	}
	e.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key) VALUES (?, ?, ?, ?, 0, 4, ?)`,
		id, space, p, id+".txt", k)
	return k
}

func (e *keepEnv) folder(id string, space int64) {
	e.t.Helper()
	e.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size) VALUES (?, ?, ?, 1, 0)`, id, space, id)
}

// version gives a file a new content (as "replace in place" will): its
// object before becomes an old version of size, replaced at released.
func (e *keepEnv) version(id string, size int64, released time.Time) (old, cur string) {
	e.t.Helper()
	old = e.key(`SELECT object_key FROM nodes WHERE id = ?`, id)
	cur = e.object()
	e.exec(`UPDATE nodes SET object_key = ?, size = 4 WHERE id = ?`, cur, id)
	e.exec(`UPDATE history_blobs SET size = ?, released_at = ? WHERE object_key = ?`, size, released.Unix(), old)
	if e.count(`SELECT count(*) FROM history_blobs WHERE object_key = ?`, old) != 1 {
		e.t.Fatalf("version of %s: %s is not an old version", id, old)
	}
	return old, cur
}

func (e *keepEnv) key(query string, args ...any) string {
	e.t.Helper()
	var k string
	if err := e.db.QueryRowContext(e.t.Context(), query, args...).Scan(&k); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
	return k
}

func (e *keepEnv) adminSpace() int64 {
	return int64(e.count(`SELECT id FROM spaces WHERE owner_id = (SELECT id FROM users WHERE username = 'admin')`))
}

// wantStoreClean checks the storage against the database: no object that
// nothing names (an orphan), no named object missing, no delete left in
// the queue.
func (e *keepEnv) wantStoreClean() {
	e.t.Helper()
	stored := map[string]bool{}
	err := e.st.(storage.Lister).List(e.t.Context(), func(o storage.Listed) error {
		if o.Key != sweepMarkerKey {
			stored[o.Key] = true
		}
		return nil
	})
	if err != nil {
		e.t.Fatal(err)
	}
	for k := range stored {
		if e.count(`SELECT count(*) FROM (SELECT 1 FROM nodes WHERE object_key = ?1 UNION ALL
			SELECT 1 FROM history_blobs WHERE object_key = ?1)`, k) == 0 {
			e.t.Errorf("object %s is stored but nothing names it (orphan)", k)
		}
	}
	rows, err := e.db.QueryContext(e.t.Context(), `SELECT object_key FROM nodes WHERE object_key IS NOT NULL
		UNION SELECT object_key FROM history_blobs`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			e.t.Fatal(err)
		}
		if !stored[k] {
			e.t.Errorf("object %s is named but no longer stored", k)
		}
	}
	if n := e.count(`SELECT count(*) FROM pending_blob_deletes`); n != 0 {
		e.t.Errorf("%d deletes left in the queue, want 0", n)
	}
}

// TestHistoryKeepTrial: three versions of a file, the sweep and the queue
// keep the old ones, the purge by age, the cap of a space with a quota,
// then Erase: at each step no orphan is left and no named object is gone.
func TestHistoryKeepTrial(t *testing.T) {
	t.Parallel()
	historyKeepTrial(t, newKeepEnv(t))
}

// TestHistoryKeepTrialS3 is the same trial on S3 (the test MinIO).
func TestHistoryKeepTrialS3(t *testing.T) {
	historyKeepTrial(t, newKeepEnvS3(t))
}

func historyKeepTrial(t *testing.T, e *keepEnv) {
	ctx := t.Context()
	sp := e.adminSpace()
	enabledAt := e.clock
	v1 := e.file("f1", sp, "")
	_, v2 := e.version("f1", 3, e.clock.Add(-40*24*time.Hour))
	_, v3 := e.version("f1", 3, e.clock.Add(-3*time.Hour))
	if n := e.count(`SELECT count(DISTINCT object_key) FROM node_history WHERE node_id = 'f1'`); n != 3 {
		t.Fatalf("f1 has %d versions in its history, want 3", n)
	}
	e.wantKept(v1, v2, v3)

	// The orphan sweep keeps an object only history_blobs names, and so
	// does the queue of deletes (a path that queued it by mistake).
	e.srv.sweepOrphans(ctx)
	e.wantKept(v1, v2, v3)
	e.exec(`INSERT INTO pending_blob_deletes (object_key, since) VALUES (?, 1), (?, 1)`, v1, v2)
	e.srv.drainBlobDeletes(ctx)
	e.wantKept(v1, v2, v3)
	e.wantStoreClean()

	// The purge by age: v1, replaced 40 days ago, goes; the floor stays at
	// the date of Enable, later than now minus the retention.
	e.srv.PurgeHistory(ctx)
	e.wantGone(v1)
	e.wantKept(v2, v3)
	if floor := e.count(`SELECT floor_at FROM history_spaces WHERE space_id = ?`, sp); int64(floor) != enabledAt.Unix() {
		t.Errorf("floor = %d, want the date of Enable %d", floor, enabledAt.Unix())
	}
	e.wantStoreClean()

	// A clock moved on: v2, replaced 3 hours before, goes 30 days later.
	e.clock = e.clock.Add(30*24*time.Hour - 4*time.Hour)
	e.srv.PurgeHistory(ctx)
	e.wantKept(v2)
	e.clock = e.clock.Add(2 * time.Hour)
	e.srv.PurgeHistory(ctx)
	e.wantGone(v2)
	e.wantKept(v3)
	e.wantStoreClean()

	// The cap of a space with a quota: half of it for all its old versions
	// together, the oldest first. 3 + 3 + 3 past 5: the two oldest go.
	e.exec(`UPDATE users SET quota_bytes = 10 WHERE username = 'admin'`)
	b1, _ := e.version("f1", 3, e.clock.Add(-3*time.Hour))
	e.file("f2", sp, "")
	b2, _ := e.version("f2", 3, e.clock.Add(-2*time.Hour))
	b3, _ := e.version("f2", 3, e.clock.Add(-1*time.Hour))
	e.srv.PurgeHistory(ctx)
	e.wantGone(b1, b2)
	e.wantKept(b3)
	if floor := e.count(`SELECT floor_at FROM history_spaces WHERE space_id = ?`, sp); int64(floor) != e.clock.Add(-2*time.Hour).Unix()+1 {
		t.Errorf("floor after the cap = %d, want just after the last version purged", floor)
	}
	// A quota lowered applies at the next run.
	e.exec(`UPDATE users SET quota_bytes = 4 WHERE username = 'admin'`)
	e.srv.PurgeHistory(ctx)
	e.wantGone(b3)
	e.wantStoreClean()
	// Later than every floor plus the retention, the floor follows now.
	e.clock = enabledAt.Add(70 * 24 * time.Hour)
	e.srv.PurgeHistory(ctx)
	if floor := e.count(`SELECT floor_at FROM history_spaces WHERE space_id = ?`, sp); int64(floor) != e.clock.Add(-30*24*time.Hour).Unix() {
		t.Errorf("floor = %d, want now - 30 days", floor)
	}

	// Erase: every old version goes, every line, every space row, the
	// settings; run again, it does nothing and fails nothing.
	e.exec(`UPDATE users SET quota_bytes = NULL WHERE username = 'admin'`)
	o1, _ := e.version("f1", 3, e.clock)
	o2, _ := e.version("f2", 3, e.clock)
	for range 2 {
		if err := e.srv.History().Erase(ctx); err != nil {
			t.Fatalf("Erase() error = %v", err)
		}
	}
	e.wantGone(o1, o2)
	for _, table := range []string{"node_history", "history_blobs", "history_spaces", "history_settings"} {
		if n := e.count(`SELECT count(*) FROM ` + table); n != 0 {
			t.Errorf("%s has %d rows after Erase, want 0", table, n)
		}
	}
	e.wantStoreClean()
	e.srv.sweepOrphans(ctx)
	e.wantStoreClean()
}

// TestHistoryUnquotedCapTakesFromTheLargestSpace: past the common cap of
// the spaces without a quota, the purge takes from the space that holds
// the most, its oldest first, then looks again; the oldest version of all,
// in the smaller space, stays.
func TestHistoryUnquotedCapTakesFromTheLargestSpace(t *testing.T) {
	t.Parallel()
	e := newKeepEnv(t)
	ctx := t.Context()
	e.exec(`INSERT INTO spaces (id, name, type) VALUES (901, 'Big', 'managed'), (902, 'Small', 'managed')`)
	if err := e.srv.History().Enable(ctx, addon.HistorySettings{
		Retention: 30 * 24 * time.Hour, UnquotedMaxBytes: addon.MinUnquotedMaxBytes,
	}); err != nil {
		t.Fatal(err)
	}
	const mb = 1_000_000
	e.file("b", 901, "")
	e.file("s", 902, "")
	small, _ := e.version("s", 500*mb, e.clock.Add(-10*time.Hour))
	var big []string
	for i := range 3 {
		k, _ := e.version("b", 600*mb, e.clock.Add(time.Duration(i-5)*time.Hour))
		big = append(big, k)
	}
	room, err := e.srv.History().Room(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if room.UnquotedBytes != 2300*mb || room.UnquotedMaxBytes != addon.MinUnquotedMaxBytes {
		t.Fatalf("Room() = %+v, want 2.3 GB under a 1 GB cap", room)
	}
	e.srv.PurgeHistory(ctx)
	e.wantGone(big...)
	e.wantKept(small)
	e.wantStoreClean()
}

// TestHistoryDeleteForGoodErasesOldVersions: emptying the trash, with a
// folder trashed in one batch, deletes the old versions of every node of
// the batch right after the commit, and so does deleting an account.
func TestHistoryDeleteForGoodErasesOldVersions(t *testing.T) {
	t.Parallel()
	e := newKeepEnv(t)
	sp := e.adminSpace()
	e.folder("dir", sp)
	e.file("a", sp, "dir")
	e.file("b", sp, "dir")
	oa, _ := e.version("a", 4, e.clock)
	ob, _ := e.version("b", 4, e.clock)
	e.file("c", sp, "")
	oc, _ := e.version("c", 4, e.clock)
	wantStatus(t, e.do(http.MethodDelete, "/api/v1/nodes/dir", nil, withCookie(e.admin)), http.StatusNoContent)
	wantStatus(t, e.do(http.MethodDelete, "/api/v1/nodes/c", nil, withCookie(e.admin)), http.StatusNoContent)
	wantStatus(t, e.do(http.MethodDelete, "/api/v1/trash/c", nil, withCookie(e.admin)), http.StatusNoContent)
	e.wantGone(oc)
	e.wantKept(oa, ob)
	wantStatus(t, e.do(http.MethodDelete, "/api/v1/trash", nil, withCookie(e.admin)), http.StatusNoContent)
	e.wantGone(oa, ob)
	e.wantStoreClean()

	// An account: its old versions, its lines and its followed space go.
	id := e.createUser(e.admin, "alex", false)
	alexSpace := int64(e.count(`SELECT id FROM spaces WHERE owner_id = ?`, id))
	if n := e.count(`SELECT recording FROM history_spaces WHERE space_id = ?`, alexSpace); n != 1 {
		t.Fatalf("a space created while recording is not followed")
	}
	e.file("x", alexSpace, "")
	ox, _ := e.version("x", 4, e.clock)
	wantStatus(t, e.do(http.MethodDelete, fmt.Sprintf("/api/v1/admin/users/%d", id), nil, withCookie(e.admin)),
		http.StatusNoContent)
	e.wantGone(ox)
	if n := e.count(`SELECT count(*) FROM node_history WHERE space_id = ?`, alexSpace) +
		e.count(`SELECT count(*) FROM history_spaces WHERE space_id = ?`, alexSpace); n != 0 {
		t.Errorf("%d history rows of the deleted account are left", n)
	}
	e.wantStoreClean()
}

// TestHistoryEnableChecksAndStartsOnce: settings out of bounds are refused,
// a second Enable writes no second starting state, and one after Disable
// starts again.
func TestHistoryEnableChecksAndStartsOnce(t *testing.T) {
	t.Parallel()
	e := newKeepEnv(t)
	ctx := t.Context()
	k := e.srv.History()
	for _, s := range []addon.HistorySettings{
		{Retention: time.Hour}, {Retention: 366 * 24 * time.Hour},
		{Retention: 24 * time.Hour, UnquotedMaxBytes: addon.MinUnquotedMaxBytes - 1},
		{Retention: 24 * time.Hour, UnquotedMaxBytes: addon.MaxUnquotedMaxBytes + 1},
	} {
		if err := k.Enable(ctx, s); !strings.Contains(fmt.Sprint(err), addon.ErrInvalidRequest.Error()) {
			t.Errorf("Enable(%+v) error = %v, want ErrInvalidRequest", s, err)
		}
	}
	baseline := func() int { return e.count(`SELECT count(*) FROM node_history WHERE kind = 'baseline'`) }
	e.file("f", e.adminSpace(), "")
	first := baseline()
	if err := k.Enable(ctx, addon.HistorySettings{Retention: 7 * 24 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	if baseline() != first {
		t.Errorf("Enable while recording wrote a new starting state")
	}
	if n := e.count(`SELECT retention_seconds FROM history_settings`); n != 7*24*3600 {
		t.Errorf("retention kept = %d, want 7 days", n)
	}
	if err := k.Disable(ctx); err != nil {
		t.Fatal(err)
	}
	e.clock = e.clock.Add(time.Hour)
	if err := k.Enable(ctx, addon.HistorySettings{Retention: 7 * 24 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	if baseline() != first+1 { // one line per node: the file f
		t.Errorf("baseline lines = %d, want %d", baseline(), first+1)
	}
	if n := e.count(`SELECT count(*) FROM history_spaces WHERE floor_at = ? AND recording = 1`, e.clock.Unix()); n == 0 {
		t.Errorf("Enable after Disable did not move the floor to now")
	}
}

// TestHistoryDeleteForGoodInChunks: a trashed folder bigger than one chunk
// goes in several transactions, and the old versions of the nodes each
// chunk deleted go with it, whether the last transaction succeeds or not.
// The chunk size is the server's own (chunkOverride), so the test runs in
// parallel with the others.
func TestHistoryDeleteForGoodInChunks(t *testing.T) {
	t.Parallel()
	e := newKeepEnv(t)
	e.srv.chunkOverride = 3
	sp := e.adminSpace()
	e.folder("big", sp)
	e.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size) VALUES ('sub', ?, 'big', 'sub', 1, 0)`, sp)
	const files = 8
	olds := map[string][]string{} // file -> the objects of its old versions
	for i := range files {
		id := fmt.Sprintf("f%d", i)
		e.file(id, sp, "sub")
		for range 2 {
			old, _ := e.version(id, 4, e.clock)
			olds[id] = append(olds[id], old)
		}
	}
	wantStatus(t, e.do(http.MethodDelete, "/api/v1/nodes/big", nil, withCookie(e.admin)), http.StatusNoContent)

	// The last transaction fails: the chunks before it stay committed.
	e.exec(`CREATE TRIGGER poison BEFORE DELETE ON nodes WHEN OLD.id = 'big' BEGIN SELECT RAISE(ABORT, 'poison'); END`)
	wantStatus(t, e.do(http.MethodDelete, "/api/v1/trash/big", nil, withCookie(e.admin)), http.StatusInternalServerError)
	left := e.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, sp)
	if left != 3 { // the three shallowest: big, sub and one file
		t.Fatalf("nodes left after the failure = %d, want 3 (the first chunks are committed)", left)
	}
	kept := 0
	for id, keys := range olds {
		if e.count(`SELECT count(*) FROM nodes WHERE id = ?`, id) == 0 {
			e.wantGone(keys...)
		} else {
			e.wantKept(keys...)
			kept++
		}
	}
	if kept != 1 {
		t.Fatalf("%d files left, want 1", kept)
	}
	if n := e.count(`SELECT count(*) FROM pending_blob_deletes`); n != 0 {
		t.Errorf("%d deletes left in the queue after the failure, want 0", n)
	}

	// The same request, repeated, finishes: no old version is left.
	e.exec(`DROP TRIGGER poison`)
	wantStatus(t, e.do(http.MethodDelete, "/api/v1/trash/big", nil, withCookie(e.admin)), http.StatusNoContent)
	for _, keys := range olds {
		e.wantGone(keys...)
	}
	if n := e.count(`SELECT count(*) FROM nodes WHERE space_id = ?`, sp); n != 0 {
		t.Errorf("%d nodes left, want 0", n)
	}
	e.wantStoreClean()
}

// TestHistoryRestartKeepsTheLinesRight: after Disable then Enable, a node
// deleted for good meanwhile gets a "gone" line at the new floor, and the
// next purge compacts the lines older than the new floor, though they lie
// before the floor the purge started from.
func TestHistoryRestartKeepsTheLinesRight(t *testing.T) {
	t.Parallel()
	e := newKeepEnv(t)
	ctx := t.Context()
	k := e.srv.History()
	sp := e.adminSpace()
	e.file("f", sp, "")
	e.file("g", sp, "")
	e.exec(`UPDATE nodes SET name = 'f2.txt' WHERE id = 'f'`)
	e.exec(`UPDATE nodes SET name = 'f3.txt' WHERE id = 'f'`)
	if n := e.count(`SELECT count(*) FROM node_history WHERE node_id = 'f'`); n < 3 {
		t.Fatalf("f has %d lines while recording, want at least 3", n)
	}
	if err := k.Disable(ctx); err != nil {
		t.Fatal(err)
	}
	e.exec(`DELETE FROM nodes WHERE id = 'g'`)
	e.clock = e.clock.Add(time.Hour)
	e.enable()
	floor := e.clock.Unix()
	if n := e.count(`SELECT count(*) FROM node_history WHERE node_id = 'g' AND kind = 'gone' AND at = ?`, floor); n != 1 {
		t.Errorf("'gone' lines of g at the new floor = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM node_history WHERE node_id = 'f' AND kind = 'baseline' AND at = ?`, floor); n != 1 {
		t.Errorf("starting lines of f at the new floor = %d, want 1", n)
	}
	if err := k.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"f", "g"} {
		if n := e.count(`SELECT count(*) FROM node_history WHERE node_id = ? AND at < ?`, id, floor); n > 1 {
			t.Errorf("%s keeps %d lines before the floor after the purge, want at most 1", id, n)
		}
	}
}
