package api

// The fixes of the review of the history's retention (PR #215): each test
// failed before its fix.

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/history"
)

// TestHistoryFailedAccountDeleteKeepsHistory: an account delete whose last
// transaction fails (here the deletion of the space) leaves the history of
// the account as it was: its space records, its lines and old versions
// stay ("a refused delete deletes nothing").
func TestHistoryFailedAccountDeleteKeepsHistory(t *testing.T) {
	t.Parallel()
	e := newKeepEnv(t)
	id := e.createUser(e.admin, "alex", false)
	sp := int64(e.count(`SELECT id FROM spaces WHERE owner_id = ?`, id))
	e.file("x", sp, "")
	ox, _ := e.version("x", 4, e.clock)
	lines := e.count(`SELECT count(*) FROM node_history WHERE space_id = ?`, sp)
	e.exec(`CREATE TRIGGER poison BEFORE DELETE ON spaces WHEN OLD.id = ` + fmt.Sprint(sp) + ` BEGIN SELECT RAISE(ABORT, 'poison'); END`)
	r := e.do(http.MethodDelete, fmt.Sprintf("/api/v1/admin/users/%d", id), nil, withCookie(e.admin))
	if r.Code == http.StatusNoContent {
		t.Fatal("delete succeeded, want a failure")
	}
	if n := e.count(`SELECT count(*) FROM users WHERE id = ?`, id); n != 1 {
		t.Fatalf("account gone after a failed delete")
	}
	if n := e.count(`SELECT recording FROM history_spaces WHERE space_id = ?`, sp); n != 1 {
		t.Errorf("failed delete: the space no longer records (recording = %d)", n)
	}
	if n := e.count(`SELECT count(*) FROM node_history WHERE space_id = ?`, sp); n != lines {
		t.Errorf("failed delete: %d history lines left of %d", n, lines)
	}
	e.wantKept(ox)
}

// TestHistoryUserDeleteRefusedThenDone: a delete refused in its last
// transaction (the account row) keeps the history; the same request,
// repeated, deletes the account and every line of its history.
func TestHistoryUserDeleteRefusedThenDone(t *testing.T) {
	t.Parallel()
	e := newKeepEnv(t)
	id := e.createUser(e.admin, "alex", false)
	sp := int64(e.count(`SELECT id FROM spaces WHERE owner_id = ?`, id))
	e.file("x", sp, "")
	ox, _ := e.version("x", 4, e.clock)
	lines := e.count(`SELECT count(*) FROM node_history WHERE space_id = ?`, sp)
	e.exec(`CREATE TRIGGER block BEFORE DELETE ON users WHEN OLD.username = 'alex'
		BEGIN SELECT RAISE(ABORT, 'blocked'); END`)
	if r := e.do(http.MethodDelete, fmt.Sprintf("/api/v1/admin/users/%d", id), nil, withCookie(e.admin)); r.Code == http.StatusNoContent {
		t.Fatal("the delete passed the blocking trigger")
	}
	if n := e.count(`SELECT recording FROM history_spaces WHERE space_id = ?`, sp); n != 1 {
		t.Errorf("failed delete: the account still exists but its space no longer records (recording = %d)", n)
	}
	if n := e.count(`SELECT count(*) FROM node_history WHERE space_id = ?`, sp); n != lines {
		t.Errorf("failed delete: %d history lines left of %d, the account still exists", n, lines)
	}
	e.exec(`DROP TRIGGER block`)
	wantStatus(t, e.do(http.MethodDelete, fmt.Sprintf("/api/v1/admin/users/%d", id), nil, withCookie(e.admin)),
		http.StatusNoContent)
	if n := e.count(`SELECT count(*) FROM node_history WHERE space_id = ?`, sp); n != 0 {
		t.Errorf("%d history lines left of a deleted account, want 0", n)
	}
	if n := e.count(`SELECT count(*) FROM history_spaces WHERE space_id = ?`, sp); n != 0 {
		t.Errorf("the deleted account's space is still followed")
	}
	e.wantGone(ox)
}

// TestHistoryRestartKeepsVersionsListed: after Disable then Enable, the
// old versions still kept stay listed (the trigger history_spaces_restart:
// "its versions stay listable"): the purge keeps every line that names a
// kept object, though it lies under the new floor.
func TestHistoryRestartKeepsVersionsListed(t *testing.T) {
	t.Parallel()
	e := newKeepEnv(t)
	ctx := t.Context()
	k := e.srv.History()
	sp := e.adminSpace()
	e.file("f", sp, "")
	v1, _ := e.version("f", 4, e.clock)
	v2, _ := e.version("f", 4, e.clock)
	if err := k.Disable(ctx); err != nil {
		t.Fatal(err)
	}
	e.clock = e.clock.Add(time.Hour)
	e.enable()
	if err := k.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	rows, err := e.srv.q.HistoryNodeLines(ctx, "f")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range rows {
		if l.ObjectKey.Valid && l.Kept == 1 {
			listed[l.ObjectKey.String] = true
		}
	}
	for _, key := range []string{v1, v2} {
		e.wantKept(key)
		if !listed[key] {
			t.Errorf("old version %s is kept and counted, but no line names it: no longer in the versions list", key)
		}
	}
}

// TestHistoryInterruptedPurgeCompactsLater: a purge stopped after the age
// step (here the cap step fails) has moved the floor without compacting;
// the next purge compacts from where the last finished compaction
// stopped, so no line stays under the floor for good.
func TestHistoryInterruptedPurgeCompactsLater(t *testing.T) {
	t.Parallel()
	e := newKeepEnv(t)
	ctx := t.Context()
	k := e.srv.History()
	sp := e.adminSpace()
	e.file("f", sp, "")
	e.exec(`UPDATE nodes SET name = 'f2.txt' WHERE id = 'f'`)
	e.exec(`UPDATE nodes SET name = 'f3.txt' WHERE id = 'f'`)
	e.file("g", sp, "")
	e.version("g", 100, e.clock.Add(40*24*time.Hour))
	e.exec(`UPDATE users SET quota_bytes = 10 WHERE username = 'admin'`)
	e.exec(`CREATE TRIGGER refuse BEFORE INSERT ON pending_blob_deletes BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	e.clock = e.clock.Add(31 * 24 * time.Hour)
	if err := k.Purge(ctx); err == nil {
		t.Fatal("first purge: want the cap step to fail")
	}
	e.exec(`DROP TRIGGER refuse`)
	for _, step := range []time.Duration{time.Hour, 400 * 24 * time.Hour} {
		e.clock = e.clock.Add(step)
		if err := k.Purge(ctx); err != nil {
			t.Fatal(err)
		}
	}
	floor := e.count(`SELECT floor_at FROM history_spaces WHERE space_id = ?`, sp)
	if n := e.count(`SELECT count(*) FROM node_history WHERE node_id = 'f' AND at < ?`, floor); n > 1 {
		t.Errorf("f keeps %d lines below the floor after 400 days, want at most 1", n)
	}
}

// TestHistoryRestartCompactsAfterOrrbyRestart: Orrby restarted between
// Enable (a space started again after Disable) and the next purge: a new
// Keeper compacts the lines before the new floor all the same.
func TestHistoryRestartCompactsAfterOrrbyRestart(t *testing.T) {
	t.Parallel()
	e := newKeepEnv(t)
	ctx := t.Context()
	sp := e.adminSpace()
	e.file("f", sp, "")
	e.exec(`UPDATE nodes SET name = 'f2.txt' WHERE id = 'f'`)
	e.exec(`UPDATE nodes SET name = 'f3.txt' WHERE id = 'f'`)
	e.file("g", sp, "")
	e.exec(`DELETE FROM nodes WHERE id = 'g'`)
	if err := e.srv.History().Disable(ctx); err != nil {
		t.Fatal(err)
	}
	e.clock = e.clock.Add(time.Hour)
	e.enable()
	floor := e.clock.Unix()
	fresh := history.NewKeeper(history.Options{DB: e.db, Now: func() time.Time { return e.clock },
		DeleteBlobs: e.srv.deleteQueuedBlobs})
	if err := fresh.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM node_history WHERE node_id = 'f' AND at < ?`, floor); n > 1 {
		t.Errorf("a fresh Keeper keeps %d lines of f below the floor after the purge, want at most 1", n)
	}
	// g was deleted before Disable: its lines all go once past the retention.
	e.clock = e.clock.Add(31 * 24 * time.Hour)
	if err := fresh.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM node_history WHERE node_id = 'g'`); n != 0 {
		t.Errorf("%d lines of a node gone before Disable stay after the purge", n)
	}
}

// TestHistoryEnableWaitsForErase: an Enable sent while Erase runs waits
// for it, then starts the history again with its settings (it was erased
// with the rest, and left the history stopped with no settings).
func TestHistoryEnableWaitsForErase(t *testing.T) {
	t.Parallel()
	e := newKeepEnv(t)
	ctx := t.Context()
	sp := e.adminSpace()
	e.file("f", sp, "")
	e.version("f", 4, e.clock)
	want := addon.HistorySettings{Retention: 40 * 24 * time.Hour}
	var k *history.Keeper
	var once sync.Once
	enabled := make(chan error, 1)
	k = history.NewKeeper(history.Options{DB: e.db, Now: func() time.Time { return e.clock },
		DeleteBlobs: func(ctx context.Context, keys []string) {
			e.srv.deleteQueuedBlobs(ctx, keys)
			// After the first chunk of Erase: an Enable comes in.
			once.Do(func() {
				go func() { enabled <- k.Enable(context.Background(), want) }()
				select {
				case err := <-enabled:
					enabled <- err
				case <-time.After(300 * time.Millisecond):
				}
			})
		}})
	if err := k.Erase(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-enabled; err != nil {
		t.Fatal(err)
	}
	got, kept, err := k.Settings(ctx)
	if err != nil || !kept || got != want {
		t.Errorf("Settings() = %+v, %v, %v; want %+v kept (the Enable after Erase)", got, kept, err, want)
	}
	if n := e.count(`SELECT count(*) FROM history_spaces WHERE recording = 1`); n == 0 {
		t.Errorf("no space records after Enable")
	}
}

// TestHistorySettingsReturnsTheKeptOnes: Settings tells the settings the
// last Enable kept, and the defaults, not kept, once erased.
func TestHistorySettingsReturnsTheKeptOnes(t *testing.T) {
	t.Parallel()
	e := newKeepEnv(t)
	ctx := t.Context()
	k := e.srv.History()
	want := addon.HistorySettings{Retention: 90 * 24 * time.Hour, UnquotedMaxBytes: 2_000_000_000}
	if err := k.Enable(ctx, want); err != nil {
		t.Fatal(err)
	}
	if got, kept, err := k.Settings(ctx); err != nil || !kept || got != want {
		t.Errorf("Settings() = %+v, %v, %v; want %+v kept", got, kept, err, want)
	}
	if err := k.Erase(ctx); err != nil {
		t.Fatal(err)
	}
	def := addon.HistorySettings{Retention: history.DefaultRetention}
	if got, kept, err := k.Settings(ctx); err != nil || kept || got != def {
		t.Errorf("Settings() after Erase = %+v, %v, %v; want %+v not kept", got, kept, err, def)
	}
}

// TestHistoryDeleteInChunksSparesOtherFiles: a deletion for good by chunks
// takes only the old versions of the nodes it deletes: those of another
// file stay, and no object of theirs is queued for delete ("still in use").
func TestHistoryDeleteInChunksSparesOtherFiles(t *testing.T) {
	t.Parallel()
	e := newKeepEnv(t)
	logs := &syncBuffer{}
	e.srv.logger = slog.New(slog.NewJSONHandler(logs, nil))
	e.srv.chunkOverride = 3
	sp := e.adminSpace()
	e.folder("big", sp)
	var gone []string
	for i := range 6 {
		id := fmt.Sprintf("f%d", i)
		e.file(id, sp, "big")
		old, _ := e.version(id, 4, e.clock)
		gone = append(gone, old)
	}
	e.file("other", sp, "")
	o1, _ := e.version("other", 4, e.clock)
	o2, _ := e.version("other", 4, e.clock)
	wantStatus(t, e.do(http.MethodDelete, "/api/v1/nodes/big", nil, withCookie(e.admin)), http.StatusNoContent)
	wantStatus(t, e.do(http.MethodDelete, "/api/v1/trash/big", nil, withCookie(e.admin)), http.StatusNoContent)
	e.wantGone(gone...)
	e.wantKept(o1, o2)
	if n := e.count(`SELECT count(*) FROM history_blobs WHERE node_id = 'other'`); n != 2 {
		t.Errorf("old versions of the other file = %d, want 2", n)
	}
	if strings.Contains(logs.String(), "still in use") {
		t.Errorf("an object of another file was queued for delete:\n%s", logs.String())
	}
}
