package addonhost

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"testing/fstest"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/history"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/secrets"
)

// restartTimeline is a team space with one file, the history added and the
// file changed once: what a restart must leave as it is.
type restartTimeline struct {
	floor, baselines, versions int
	file                       string
}

func newRestartTimeline(t *testing.T, e *historyEnv) restartTimeline {
	t.Helper()
	e.exec(`INSERT INTO spaces (id, name, type) VALUES (300, 'Team', 'managed')`)
	const f1 = "11111111-1111-4111-8111-111111111111"
	e.exec(`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, object_key) VALUES (?, 300, NULL, 'plan.txt', 0, 4, ?)`, f1, e.object())
	e.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (300, NULL, 'user', (SELECT id FROM users WHERE username = 'sam'), 'read')`)
	mustApply(t, e.reg, Change{ID: history.ID})
	time.Sleep(1100 * time.Millisecond)
	e.exec(`UPDATE nodes SET object_key = ? WHERE id = ?`, e.object(), f1)
	_, b := e.historyOf(http.MethodGet, "/nodes/"+f1+"/versions", "", e.user)
	tl := restartTimeline{
		floor:     e.n(`SELECT floor_at FROM history_spaces WHERE space_id = 300`),
		baselines: e.n(`SELECT count(*) FROM node_history WHERE kind = 'baseline'`),
		versions:  len(b["versions"].([]any)),
		file:      f1,
	}
	// The next start must not land in the same second as the floor, or a
	// floor moved to "now" would look unchanged.
	time.Sleep(1100 * time.Millisecond)
	return tl
}

// restart stops the registry, as Orrby's shutdown does, then boots a new
// registry and server on the same database with vault.
func (e *historyEnv) restart(t *testing.T, vault *secrets.Store) {
	t.Helper()
	e.reg.Stop()
	sched := scheduler.New(scheduler.Options{})
	reg := New(Options{DB: e.db, Logger: slog.New(slog.DiscardHandler), Addons: []addon.Addon{history.New()},
		Scheduler: sched, Secrets: vault, StartTimeout: 2 * time.Second, BackupDir: e.backups, DrainTimeout: time.Second})
	t.Cleanup(func() { reg.Stop(); _ = sched.Stop(context.Background()) })
	srv, err := api.NewServer(api.Options{Logger: slog.New(slog.DiscardHandler), DB: e.db, MountsDir: t.TempDir(),
		PasswordParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, Storage: e.st, UploadDir: t.TempDir(), Addons: reg, Secrets: vault})
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Boot(t.Context(), srv); err != nil {
		t.Fatal(err)
	}
	e.reg = reg
	e.h = srv.Handler(fstest.MapFS{"200.html": {Data: []byte("<!doctype html>")}})
}

// checkKept fails when the restart stopped the recording, moved the floor or
// wrote a starting state again.
func (e *historyEnv) checkKept(t *testing.T, tl restartTimeline) {
	t.Helper()
	if n := e.n(`SELECT recording FROM history_spaces WHERE space_id = 300`); n != 1 {
		t.Errorf("recording = %d after the restart, want 1", n)
	}
	if f := e.n(`SELECT floor_at FROM history_spaces WHERE space_id = 300`); f != tl.floor {
		t.Errorf("floor %d after the restart, want %d (the past before it became out of reach)", f, tl.floor)
	}
	if n := e.n(`SELECT count(*) FROM node_history WHERE kind = 'baseline'`); n != tl.baselines {
		t.Errorf("%d baseline lines after the restart, want %d", n, tl.baselines)
	}
}

// A restart of Orrby (Registry.Stop, then a new Boot) neither stops the
// recording, nor moves the floor, nor writes a starting state again.
func TestRevDRestartKeepsTheTimeline(t *testing.T) {
	e := newHistoryEnv(t)
	tl := newRestartTimeline(t, e)
	vault, err := secrets.Open(t.Context(), e.db, nil, filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	e.restart(t, vault)
	e.checkKept(t, tl)
	code, b := e.historyOf(http.MethodGet, "/nodes/"+tl.file+"/versions", "", e.user)
	if vs, ok := b["versions"].([]any); code != http.StatusOK || !ok || len(vs) != tl.versions {
		t.Errorf("versions after the restart: %d %v, want 200 with %d versions", code, b, tl.versions)
	}
	if code, b := e.historyOf(http.MethodGet, "/spaces/300/children?at="+strconv.Itoa(tl.floor), "", e.user); code != http.StatusOK {
		t.Errorf("children at the old floor after the restart: %d %v, want 200", code, b)
	}
}

// A start whose Apply fails (stored settings refused) puts the component in
// error, and its Stop leaves the recording on: the triggers go on writing,
// and adding it again finds the same timeline.
func TestRestartWithApplyFailingKeepsRecording(t *testing.T) {
	e := newHistoryEnv(t)
	tl := newRestartTimeline(t, e)
	e.exec(`UPDATE addons SET settings = '{"retentionDays":0}' WHERE id = ?`, history.ID)
	vault, err := secrets.Open(t.Context(), e.db, nil, filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	e.restart(t, vault)
	if st := stateOf(e.reg.byID[history.ID]); st != api.AddonInError {
		t.Fatalf("state %v with refused settings, want in error", st)
	}
	e.checkKept(t, tl)
	before := e.n(`SELECT count(*) FROM node_history`)
	e.exec(`UPDATE nodes SET name = 'plan2.txt' WHERE id = ?`, tl.file)
	if n := e.n(`SELECT count(*) FROM node_history`); n <= before {
		t.Errorf("a rename while the component is in error wrote no line (%d, then %d)", before, n)
	}
}

// A start with the secret store locked puts the component in error (it may
// not seal version ids), and leaves the recording and the floor as they are.
func TestRestartWithLockedVaultKeepsRecording(t *testing.T) {
	e := newHistoryEnv(t)
	tl := newRestartTimeline(t, e)
	first, err := secrets.Open(t.Context(), e.db, nil, filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	// A secret sealed with one key, the store opened with another: locked.
	if err := first.Put(t.Context(), "test.locked", secrets.NewValue("x")); err != nil && !errors.Is(err, secrets.ErrLocked) {
		t.Fatal(err)
	}
	vault, err := secrets.Open(t.Context(), e.db, nil, filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	if !vault.Locked() {
		t.Fatal("the store is not locked")
	}
	e.restart(t, vault)
	if st := stateOf(e.reg.byID[history.ID]); st != api.AddonInError {
		t.Fatalf("state %v with the store locked, want in error", st)
	}
	e.checkKept(t, tl)
}

// Removing the component, data kept, stops the recording: it is the only
// change that does.
func TestRemoveStopsTheRecording(t *testing.T) {
	e := newHistoryEnv(t)
	tl := newRestartTimeline(t, e)
	mustApply(t, e.reg, Change{ID: history.ID, Remove: true})
	if n := e.n(`SELECT count(*) FROM history_spaces WHERE recording = 1`); n != 0 {
		t.Errorf("%d spaces still recording after the removal", n)
	}
	if f := e.n(`SELECT floor_at FROM history_spaces WHERE space_id = 300`); f != tl.floor {
		t.Errorf("floor %d after the removal, want %d (kept)", f, tl.floor)
	}
}

// A component in error is removed the same way: the recording stops.
func TestRemoveInErrorStopsTheRecording(t *testing.T) {
	e := newHistoryEnv(t)
	newRestartTimeline(t, e)
	e.exec(`UPDATE addons SET settings = '{"retentionDays":0}' WHERE id = ?`, history.ID)
	vault, err := secrets.Open(t.Context(), e.db, nil, filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	e.restart(t, vault)
	mustApply(t, e.reg, Change{ID: history.ID, Remove: true})
	if n := e.n(`SELECT count(*) FROM history_spaces WHERE recording = 1`); n != 0 {
		t.Errorf("%d spaces still recording after removing the component in error", n)
	}
}

// Saving the settings of a running component (PUT) neither moves the floor
// nor writes a starting state again: HistoryStartSpace only starts a space
// not recording yet.
func TestSettingsSaveKeepsTheFloor(t *testing.T) {
	e := newHistoryEnv(t)
	tl := newRestartTimeline(t, e)
	e.want(e.do(http.MethodPut, "/api/v1/admin/addons/history/settings", `{"retentionDays":90}`, e.admin), http.StatusOK)
	e.checkKept(t, tl)
}

// A space created after the add (an account created since) is recorded.
func TestRevDSpaceCreatedAfterTheAdd(t *testing.T) {
	e := newHistoryEnv(t)
	mustApply(t, e.reg, Change{ID: history.ID})
	e.want(e.do(http.MethodPost, "/api/v1/admin/users", `{"username":"alex","password":"user-password-2","isAdmin":false}`, e.admin), http.StatusCreated)
	sp := e.n(`SELECT id FROM spaces WHERE owner_id = (SELECT id FROM users WHERE username = 'alex')`)
	if n := e.n(`SELECT count(*) FROM history_spaces WHERE space_id = ? AND recording = 1`, sp); n != 1 {
		t.Errorf("the space of an account created after the add is not recorded")
	}
}
