package filecryptmove

import (
	"errors"
	"fmt"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// The screen sends the row's problems count (every kind, a missing key
// included): Approve takes that count, and refuses the unapproved kinds
// alone.
func TestApproveCountsMissing(t *testing.T) {
	v := newEnv(t)
	v.start(filecrypt.StateEncrypting) // empty: on
	p := randBytes(70_000)
	s := v.sealed(p)
	v.node("d-damaged", p, s[:filecrypt.PayloadStart+5], true)
	v.node("d-missing", randBytes(100), nil, true)
	ok := randBytes(100)
	v.node("d-ok", ok, v.sealed(ok), true)
	v.start(filecrypt.StateDecrypting)
	r := v.run(pausedFor("problems"))
	if r.ProblemsCount != 2 {
		t.Fatalf("problems_count %d, want 2: %v", r.ProblemsCount, v.problems())
	}
	if err := v.e.Approve(v.ctx, 1); !errors.Is(err, ErrProblemsChanged) {
		t.Fatalf("Approve(the damaged one only) = %v, want ErrProblemsChanged", err)
	}
	if err := v.e.Approve(v.ctx, r.ProblemsCount); err != nil {
		t.Fatalf("Approve(%d, as the screen shows) = %v", r.ProblemsCount, err)
	}
	v.run(in("off"))
}

// A key in the delete queue without its object is only announced (V4
// point 4): it is not missing.
func TestQueuedKeyNotMissing(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.exec(`INSERT INTO pending_blob_deletes (object_key, since) VALUES ('thumbs/q-1', 1)`)
	v.start(filecrypt.StateEncrypting)
	r := v.run(in("on"))
	if r.ProblemsCount != 0 {
		t.Fatalf("problems_count %d: %v", r.ProblemsCount, v.problems())
	}
}

// A key noted missing in a round, gone (or queued) by the last tour,
// leaves the problems: the pass ends without it.
func TestLastTourDropsGoneMissing(t *testing.T) {
	for _, c := range []struct {
		name, then string
	}{
		{"gone", `DELETE FROM nodes WHERE object_key = 'm-1'`},
		{"queued", `INSERT INTO pending_blob_deletes (object_key, since) VALUES ('m-1', 1)`},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := newEnv(t)
			v.file("k-1", 10)
			v.node("m-1", randBytes(100), nil, true)
			var once bool
			v.e.at = func(step, _ string) bool {
				if step == "finish" && !once {
					once = true
					if n := len(v.problems()); n != 1 {
						t.Errorf("before the last tour: %d problems, want the missing one", n)
					}
					v.exec(c.then)
				}
				return false
			}
			v.start(filecrypt.StateEncrypting)
			r := v.run(in("on"))
			if r.ProblemsCount != 0 || len(v.problems()) != 0 {
				t.Fatalf("problems_count %d: %v", r.ProblemsCount, v.problems())
			}
		})
	}
}

// A versioned bucket without the right to delete a version (V1
// versions_kept): the temporaries go with no version, as AWS asks, and the
// pass ends (R3).
func TestVersionedNoDeleteRightEnds(t *testing.T) {
	v := newEnv(t)
	v.s3.versioned, v.s3.denyVersion = true, true
	v.s3.guards = &storage.BucketGuards{Versioning: filecrypt.VersioningEnabled, ObjectLock: filecrypt.SettingOff,
		Replication: filecrypt.SettingOff}
	v.file("k-1", 10)
	v.file("k-2", 10)
	v.s3.mu.Lock()
	v.s3.temps["k-1"] = fobj{data: []byte("stale"), ver: "v99"} // a temporary a stop left
	v.s3.mu.Unlock()
	v.start(filecrypt.StateEncrypting)
	r := v.run(in("on"))
	if r.VersionsKept != 2 || r.ObjectsDone != 2 {
		t.Fatalf("done %d, versions kept %d, want 2, 2", r.ObjectsDone, r.VersionsKept)
	}
	v.checkAll(filecrypt.Ours)
	v.s3.mu.Lock()
	defer v.s3.mu.Unlock()
	if len(v.s3.temps) != 0 || v.s3.tempVersionDenied != 0 {
		t.Fatalf("temporaries left %d, versions tried %d", len(v.s3.temps), v.s3.tempVersionDenied)
	}
}

// The guards say a version can be deleted, the service refuses it: the
// cleanup and the end log and count it, and the pass still ends (R3).
func TestTempVersionRefusedNotFatal(t *testing.T) {
	v := newEnv(t)
	v.s3.versioned, v.s3.denyVersion = true, true // guards nil: deletable
	v.file("k-1", 10)
	v.s3.mu.Lock()
	v.s3.temps["k-1"] = fobj{data: []byte("stale"), ver: "v99"}
	v.s3.mu.Unlock()
	v.start(filecrypt.StateEncrypting)
	r := v.run(in("on"))
	// The stale temporary's version (cleanup) and the replaced version.
	if r.VersionsKept != 2 || r.ObjectsDone != 1 {
		t.Fatalf("done %d, versions kept %d, want 1, 2", r.ObjectsDone, r.VersionsKept)
	}
	v.s3.mu.Lock()
	defer v.s3.mu.Unlock()
	if len(v.s3.temps) != 0 || v.s3.tempVersionDenied < 2 {
		t.Fatalf("temporaries left %d, versions refused %d", len(v.s3.temps), v.s3.tempVersionDenied)
	}
}

// stop left true without a paused row (an auto-pause whose write failed):
// the loop goes on, and the pass ends (S1).
func TestStopWithoutPausedRowHeals(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.start(filecrypt.StateEncrypting)
	v.e.pauseFailed.Store(true) // as autoPause leaves it when its write fails
	v.e.stop.Store(true)
	r := v.run(in("on"))
	if r.ObjectsDone != 1 {
		t.Fatalf("done %d, want 1", r.ObjectsDone)
	}
}

// The engine's end of a pass leaves a pass paused meanwhile alone (S2): a
// Pause between the read of the row and the end is kept.
func TestFinishUnpausedKeepsAPause(t *testing.T) {
	v := newEnv(t)
	v.file("k-1", 10)
	v.start(filecrypt.StateEncrypting)
	r := v.row()
	v.exec(`UPDATE files_crypt SET paused = 1, pause_reason = 'admin'`)
	n, err := v.h.q.FinishFilesCryptPassUnpaused(v.ctx, store.FinishFilesCryptPassUnpausedParams{
		To: "on", Now: 9, From: r.State, PassID: r.PassID})
	if err != nil || n != 0 {
		t.Fatalf("FinishFilesCryptPassUnpaused(paused) = %d, %v, want 0", n, err)
	}
	if r := v.row(); r.State != "encrypting" || r.Paused != 1 {
		t.Fatalf("row %s paused %d, want encrypting paused", r.State, r.Paused)
	}
	v.exec(`UPDATE files_crypt SET paused = 0, pause_reason = ''`)
	n, err = v.h.q.FinishFilesCryptPassUnpaused(v.ctx, store.FinishFilesCryptPassUnpausedParams{
		To: "on", Now: 9, From: r.State, PassID: r.PassID})
	if err != nil || n != 1 {
		t.Fatalf("FinishFilesCryptPassUnpaused(running) = %d, %v, want 1", n, err)
	}
}

// The guards (whose probe writes objects) are read once per pass, not at
// each round (S3); a new pass reads them again.
func TestGuardsReadOncePerPass(t *testing.T) {
	v := newEnv(t)
	v.s3.versioned = true
	for i := range 3 {
		v.file(fmt.Sprintf("g-%d", i), 1000+i)
	}
	v.start(filecrypt.StateEncrypting)
	v.run(in("on"))
	if reads := v.s3.guardsReads.Load(); reads != 1 {
		t.Fatalf("the guards were read %d times in one pass, want 1", reads)
	}
	v.start(filecrypt.StateDecrypting)
	v.run(in("off"))
	if reads := v.s3.guardsReads.Load(); reads != 2 {
		t.Fatalf("the guards were read %d times in two passes, want 2", reads)
	}
}
