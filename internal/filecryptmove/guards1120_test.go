package filecryptmove

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// hookDB is the database, with a hook before the n-th read of the row and
// one before the write that ends a pass (either form of it).
type hookDB struct {
	store.DBTX
	gets     atomic.Int64
	onGet    func(n int64)
	onFinish func()
}

func (d *hookDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, "-- name: GetFilesCrypt ") {
		n := d.gets.Add(1)
		if d.onGet != nil {
			d.onGet(n)
		}
	}
	return d.DBTX.QueryRowContext(ctx, query, args...)
}

func (d *hookDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if strings.Contains(query, "-- name: FinishFilesCryptPass") && d.onFinish != nil {
		d.onFinish()
	}
	return d.DBTX.ExecContext(ctx, query, args...)
}

// hooked puts a hookDB under the engine's reads and writes.
func (v *env) hooked() *hookDB {
	d := &hookDB{DBTX: v.h.sqlDB}
	v.h.q = store.New(d)
	return d
}

// healEnv is an encrypting pass with one file to handle, as a stop left it:
// stop and pauseFailed as given, the row not paused.
func healEnv(t *testing.T, stop, failed bool) *env {
	t.Helper()
	v := newEnv(t)
	v.file("k-1", 10)
	v.start(filecrypt.StateEncrypting)
	v.e.clean.Store(false) // the cleanup reads nothing the test counts
	v.e.stop.Store(stop)
	v.e.pauseFailed.Store(failed)
	return v
}

// An administrator's pause is never lifted by the loop, whatever the flag
// says (S1): stop stays set, the flag too, the row stays paused.
func TestHealKeepsAnAdminPause(t *testing.T) {
	v := healEnv(t, false, true)
	if err := v.e.Pause(v.ctx); err != nil {
		t.Fatal(err)
	}
	v.e.pauseFailed.Store(true) // as if an earlier auto-pause had failed
	v.e.step(v.ctx)
	if !v.e.stop.Load() || !v.e.pauseFailed.Load() {
		t.Fatalf("stop %v, pauseFailed %v after a step on an admin pause, want both set", v.e.stop.Load(), v.e.pauseFailed.Load())
	}
	if r := v.row(); r.Paused != 1 || r.PauseReason != "admin" || r.ObjectsDone != 0 {
		t.Fatalf("row %+v, want paused by the admin, nothing done", r)
	}
}

// The row the step read says paused (an admin pause): the guard is on that
// row, not on a later read that says otherwise (S1).
func TestHealGuardOnTheRowRead(t *testing.T) {
	v := healEnv(t, true, true)
	v.exec(`UPDATE files_crypt SET paused = 1, pause_reason = 'admin'`)
	d := v.hooked()
	d.onGet = func(n int64) {
		if n == 2 { // the re-read of the heal: the pause is gone meanwhile
			v.exec(`UPDATE files_crypt SET paused = 0, pause_reason = ''`)
		}
	}
	v.e.step(v.ctx)
	if !v.e.stop.Load() || !v.e.pauseFailed.Load() {
		t.Fatalf("stop %v, pauseFailed %v: a pause seen by the step was healed", v.e.stop.Load(), v.e.pauseFailed.Load())
	}
	if d.gets.Load() < 1 {
		t.Fatal("the hook never ran")
	}
}

// An administrator pauses between the step's read and the heal's re-read:
// the re-read says paused, nothing is healed (S1).
func TestHealGuardOnTheRowReread(t *testing.T) {
	v := healEnv(t, true, true)
	d := v.hooked()
	d.onGet = func(n int64) {
		if n == 2 {
			v.exec(`UPDATE files_crypt SET paused = 1, pause_reason = 'admin'`)
		}
	}
	v.e.step(v.ctx)
	if d.gets.Load() < 2 {
		t.Fatalf("the row was read %d times, want the re-read of the heal", d.gets.Load())
	}
	if !v.e.stop.Load() || !v.e.pauseFailed.Load() {
		t.Fatalf("stop %v, pauseFailed %v: a pause that came first was healed", v.e.stop.Load(), v.e.pauseFailed.Load())
	}
	if r := v.row(); r.Paused != 1 || r.ObjectsDone != 0 {
		t.Fatalf("row %+v, want paused, nothing done", r)
	}
}

// A stop that is not the mark of a failed auto-pause (an admin's, a wanted
// stop) is never healed: the object waits (S1).
func TestHealNeedsTheFlag(t *testing.T) {
	v := healEnv(t, true, false)
	v.e.step(v.ctx)
	if !v.e.stop.Load() {
		t.Fatal("stop was lowered without a failed auto-pause")
	}
	if r := v.row(); r.ObjectsDone != 0 || r.State != "encrypting" {
		t.Fatalf("row %+v, want nothing done", r)
	}
}

// An object still in progress (one still inside autoPause) keeps the heal
// from running; once it is done, the heal goes on and the pass ends (S1).
func TestHealWaitsForObjects(t *testing.T) {
	v := healEnv(t, true, true)
	v.e.objs.add()
	v.e.step(v.ctx)
	if !v.e.stop.Load() || !v.e.pauseFailed.Load() {
		t.Fatalf("stop %v, pauseFailed %v: healed with an object in progress", v.e.stop.Load(), v.e.pauseFailed.Load())
	}
	v.e.objs.done()
	v.e.step(v.ctx)
	if r := v.row(); r.State != "on" || r.ObjectsDone != 1 {
		t.Fatalf("row %+v after the object was done, want the pass ended", r)
	}
	if v.e.stop.Load() || v.e.pauseFailed.Load() {
		t.Fatal("the heal left stop or pauseFailed set")
	}
}

// An action that holds actMu keeps the heal from running (S1).
func TestHealWaitsForAnAction(t *testing.T) {
	v := healEnv(t, true, true)
	v.e.actMu.Lock()
	v.e.step(v.ctx)
	held := v.e.stop.Load() && v.e.pauseFailed.Load()
	v.e.actMu.Unlock()
	if !held {
		t.Fatal("healed while an action held actMu")
	}
}

// The flag is set by an auto-pause whose write fails, and cleared by the
// one that pauses the row (S1).
func TestAutoPauseFlag(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.start(filecrypt.StateEncrypting)
	v.h.q = store.New(&refusePause{DBTX: v.h.sqlDB})
	v.e.autoPause(v.ctx, filecrypt.PauseKeyLocked)
	if !v.e.pauseFailed.Load() || !v.e.stop.Load() {
		t.Fatalf("after a failed write: pauseFailed %v, stop %v, want both set", v.e.pauseFailed.Load(), v.e.stop.Load())
	}
	if r := v.row(); r.Paused != 0 {
		t.Fatalf("row paused after a refused write: %+v", r)
	}
	v.h.q = store.New(v.h.sqlDB)
	v.e.autoPause(v.ctx, filecrypt.PauseKeyLocked)
	if v.e.pauseFailed.Load() {
		t.Fatal("pauseFailed stays set after the row was paused")
	}
	if r := v.row(); r.Paused != 1 || r.PauseReason != "key_locked" {
		t.Fatalf("row %+v, want paused for key_locked", r)
	}
}

// A pause that comes after the end's last read is kept (S2): the end is
// not written, Crypt keeps its state, no end line is journaled, and the
// pass goes on once resumed.
func TestFinishKeepsAPauseThatCameLast(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.start(filecrypt.StateEncrypting)
	d := v.hooked()
	d.onFinish = func() { v.exec(`UPDATE files_crypt SET paused = 1, pause_reason = 'admin'`) }
	if next := v.e.step(v.ctx); next != 0 {
		t.Fatalf("step = %v, want 0", next)
	}
	if r := v.row(); r.State != "encrypting" || r.Paused != 1 || r.ObjectsDone != 1 {
		t.Fatalf("row %+v, want encrypting, paused, the object done", r)
	}
	if st := v.h.crypt.State(); st != filecrypt.StateEncrypting {
		t.Fatalf("Crypt state %v, want encrypting", st)
	}
	if a := v.h.actions(); slices.Contains(a, audit.StorageFilesEncryptionFinished) {
		t.Fatalf("an end line was journaled: %v", a)
	}
}

// The guards are read again when a paused pass is resumed (S3): the bucket
// may have changed while it was paused.
func TestResumeReadsTheGuardsAgain(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.start(filecrypt.StateEncrypting)
	pass := v.row().PassID
	raw := v.e.raw()
	if g := v.e.guardsOf(v.ctx, raw, pass); g.Versioning != filecrypt.VersioningOff {
		t.Fatalf("first guards %+v, want no versioning", g)
	}
	if err := v.e.Pause(v.ctx); err != nil {
		t.Fatal(err)
	}
	v.s3.mu.Lock()
	v.s3.guards = &storage.BucketGuards{Versioning: filecrypt.VersioningEnabled, ObjectLock: filecrypt.SettingOff,
		Replication: filecrypt.SettingOff, CanDeleteVersions: true}
	v.s3.mu.Unlock()
	if err := v.e.Resume(v.ctx); err != nil {
		t.Fatal(err)
	}
	g := v.e.guardsOf(v.ctx, raw, pass)
	if g.Versioning != filecrypt.VersioningEnabled || !g.CanDeleteVersions {
		t.Fatalf("guards after the resume %+v, want the new ones", g)
	}
	if reads := v.s3.guardsReads.Load(); reads != 2 {
		t.Fatalf("the guards were read %d times, want 2", reads)
	}
}

// A decrypting pass whose only problem is a foreign header pauses for the
// approval, refuses a count that changed, and ends once approved (M30).
func TestApproveForeignHeaderAlone(t *testing.T) {
	v := newEnv(t)
	v.start(filecrypt.StateEncrypting) // empty: on
	v.node("d-foreign", []byte("the file"), v.sealed([]byte("other content")), true)
	v.start(filecrypt.StateDecrypting)
	r := v.run(settled)
	if r.Paused != 1 || r.PauseReason != "problems" || r.State != "decrypting" {
		t.Fatalf("row %+v, want decrypting, paused for problems", r)
	}
	if p := v.problems(); len(p) != 1 || p["d-foreign"] != "foreign_header" {
		t.Fatalf("problems %v", p)
	}
	if err := v.e.Approve(v.ctx, 2); !errors.Is(err, ErrProblemsChanged) {
		t.Fatalf("Approve(2) = %v, want ErrProblemsChanged", err)
	}
	if r := v.row(); r.State != "decrypting" || r.Paused != 1 {
		t.Fatalf("row %+v after a refused approval, want still paused", r)
	}
	if err := v.e.Approve(v.ctx, 1); err != nil {
		t.Fatal(err)
	}
	v.run(in("off"))
}

// A missing key whose object is absent, with an upload intent only, is
// announced, not missing (R2a; the pending delete is TestQueuedKeyNotMissing).
func TestIntentKeyNotMissing(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.node("i-1", randBytes(100), nil, true)
	v.exec(`INSERT INTO upload_intents (object_key, upload_id, since) VALUES ('i-1', 'u-1', 1)`)
	v.start(filecrypt.StateEncrypting)
	r := v.run(in("on"))
	if r.ProblemsCount != 0 || len(v.problems()) != 0 {
		t.Fatalf("problems_count %d: %v", r.ProblemsCount, v.problems())
	}
}

// A missing key still absent at the last tour, neither gone nor announced,
// stays in the problems, and the count does not change (R2b).
func TestLastTourKeepsAMissingKeyStillAbsent(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.node("m-1", randBytes(100), nil, true)
	v.start(filecrypt.StateEncrypting)
	r := v.run(settled)
	if r.ProblemsCount != 1 {
		t.Fatalf("problems_count %d, want 1: %v", r.ProblemsCount, v.problems())
	}
	if p := v.problems(); len(p) != 1 || p["m-1"] != "missing" {
		t.Fatalf("problems %v, want m-1 missing", p)
	}
}
