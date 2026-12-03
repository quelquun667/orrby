package space

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Guards of the purge helpers and of the manager's check that no other test
// pinned down (found by mutation).

// CancelPurge forgets the token it put back: a token kept in the purging
// list would make CleanPurges skip a real leftover of that name forever.
func TestCancelPurgeForgetsTheToken(t *testing.T) {
	f := newMountFixture(t)
	f.write("a.txt", "a")
	tok, err := f.sp.PurgeLater(f.ctx, "a.txt")
	must(t, err)
	must(t, f.sp.CancelPurge(f.ctx, tok))
	f.sp.mu.RLock()
	_, kept := f.sp.purging[tok]
	f.sp.mu.RUnlock()
	if kept {
		t.Error("the token is still listed as being purged after CancelPurge")
	}
	// The same name left by a crash is then cleaned.
	f.write(".trash/.purge-"+tok+"/f", "crash")
	if n, err := f.sp.CleanPurges(f.ctx); err != nil || n != 1 {
		t.Errorf("CleanPurges = %d, %v", n, err)
	}
}

// A read-only space is never written to, even to clean the leftovers of a
// crash.
func TestMaintainLeavesAReadOnlySpaceAlone(t *testing.T) {
	f := newMountFixture(t)
	f.write(".trash/.purge-left/f", "x")
	f.sp.SetFlags(true, false)
	must(t, f.sp.Maintain(f.ctx))
	if !exists(t, f.abs(".trash/.purge-left/f")) {
		t.Error("Maintain removed something in a read-only space")
	}
}

// A cancelled context stops the cleaning before it removes anything.
func TestCleanPurgesStopsOnACancelledContext(t *testing.T) {
	f := newMountFixture(t)
	f.write(".trash/.purge-left/f", "x")
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	n, err := f.sp.CleanPurges(ctx)
	if err == nil || n != 0 {
		t.Errorf("CleanPurges(cancelled) = %d, %v", n, err)
	}
	if !exists(t, f.abs(".trash/.purge-left/f")) {
		t.Error("an item was removed after the context was cancelled")
	}
}

// A check on a replaced root (suspect_empty) does not start a full scan while
// the indexed folder is still not back: it would run every CheckEvery.
func TestCheckDoesNotRescanAReplacedRoot(t *testing.T) {
	f, m, run, _, ctx := runFixture(t)
	f.write("d0/a.txt", "a")
	m.fullScan(ctx, run, false)
	away := f.root + ".away"
	must(t, os.Rename(f.root, away))
	must(t, os.Mkdir(f.root, 0o750))
	must(t, os.WriteFile(filepath.Join(f.root, "new.txt"), []byte("n"), 0o600))
	m.fullScan(ctx, run, false)
	if run.state != StateSuspectEmpty {
		t.Fatalf("replaced root: %s", run.state)
	}
	before := run.scanner.Progress().StartedAt
	m.check(ctx, run)
	if run.state != StateSuspectEmpty {
		t.Fatalf("after a check: %s", run.state)
	}
	if got := run.scanner.Progress().StartedAt; !got.Equal(before) {
		t.Errorf("the check started a full scan (%v then %v)", before, got)
	}
}
