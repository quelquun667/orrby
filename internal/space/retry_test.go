package space

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetryDelay(t *testing.T) {
	for fails, want := range map[int]time.Duration{
		1: 30 * time.Second, 2: time.Minute, 3: 2 * time.Minute, 7: 32 * time.Minute,
		8: time.Hour, 9: time.Hour, 1000: time.Hour,
	} {
		if got := RetryDelay(fails); got != want {
			t.Errorf("RetryDelay(%d) = %s, want %s", fails, got, want)
		}
	}
}

// countIndex counts the full scans (Count is called once per checkRoot) and
// fails them while failing is set.
type countIndex struct {
	*StoreIndex
	counts  atomic.Int32
	failing atomic.Bool
	byID    atomic.Int32
}

func (c *countIndex) Count(ctx context.Context) (int64, error) {
	c.counts.Add(1)
	if c.failing.Load() {
		return 0, errors.New("disk I/O error")
	}
	return c.StoreIndex.Count(ctx)
}

func (c *countIndex) ByFileID(ctx context.Context, id FileID) ([]Indexed, error) {
	c.byID.Add(1)
	return c.StoreIndex.ByFileID(ctx, id)
}

// runFixture is one mounted space run by a manager without a database row.
func runFixture(t *testing.T) (*mfix, *Manager, *mountRun, *countIndex, context.Context) {
	t.Helper()
	f := newMountFixture(t)
	ci := &countIndex{StoreIndex: f.idx}
	m := NewManager(ManagerConfig{MountsDir: f.mounts, DataDir: f.data, IndexFor: func(int64) Index { return ci }})
	run := &mountRun{id: f.spaceID, cfg: f.cfg(), index: ci, done: make(chan struct{}), req: make(chan bool, 1)}
	m.mounts[run.id] = run
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return f, m, run, ci, ctx
}

// A scan that fails is tried again after 30 s, 1 min, 2 min…, not at every
// check; a success starts over.
func TestManagerRetriesWithBackoff(t *testing.T) {
	f, m, run, ci, ctx := runFixture(t)
	f.write("a.txt", "a")
	ci.failing.Store(true)
	m.fullScan(ctx, run, false)
	if run.state != StateError || run.fails != 1 || time.Until(run.retryAt) < 25*time.Second {
		t.Fatalf("after a failure: %s, %d fails, retry in %s", run.state, run.fails, time.Until(run.retryAt))
	}
	n := ci.counts.Load()
	m.check(ctx, run)
	if ci.counts.Load() != n {
		t.Error("a check scanned again before the delay")
	}
	run.retryAt = time.Now().Add(-time.Second)
	m.check(ctx, run)
	if ci.counts.Load() == n || run.fails != 2 || time.Until(run.retryAt) < 55*time.Second {
		t.Errorf("after the delay: %d fails, retry in %s", run.fails, time.Until(run.retryAt))
	}
	ci.failing.Store(false)
	run.retryAt = time.Time{}
	m.check(ctx, run)
	if run.state != StateReady || run.fails != 0 {
		t.Errorf("after a success: %s, %d fails", run.state, run.fails)
	}
}

// A root refused (swapped for a link that leaves the mounts folder) keeps
// the space's one scanner; the root put back, the same scanner goes on. A
// replaced root (suspect_empty) comes back by itself at a check once the
// indexed folder is back.
func TestManagerOneScannerPerSpace(t *testing.T) {
	f, m, run, _, ctx := runFixture(t)
	f.write("d0/a.txt", "a")
	f.write("d1/b.txt", "b")
	m.fullScan(ctx, run, false)
	sc := run.scanner
	if run.state != StateReady || sc == nil {
		t.Fatalf("first scan: %s", run.state)
	}
	away := f.root + ".away"
	must(t, os.Rename(f.root, away))
	must(t, os.Symlink(t.TempDir(), f.root))
	m.fullScan(ctx, run, false)
	if run.state != StateError || run.problem == "" || run.scanner != sc {
		t.Fatalf("refused root: %s %q, same scanner %v", run.state, run.problem, run.scanner == sc)
	}
	if _, err := m.Space(run.id); !errors.Is(err, ErrOffline) {
		t.Errorf("Space while refused = %v", err)
	}
	must(t, os.Remove(f.root))
	must(t, os.Rename(away, f.root))
	run.retryAt = time.Time{}
	m.check(ctx, run)
	if run.state != StateReady || run.problem != "" || run.scanner != sc {
		t.Fatalf("root back: %s %q, same scanner %v", run.state, run.problem, run.scanner == sc)
	}

	must(t, os.Rename(f.root, away))
	must(t, os.Mkdir(f.root, 0o750))
	must(t, os.WriteFile(filepath.Join(f.root, "new.txt"), []byte("n"), 0o600))
	m.fullScan(ctx, run, false)
	if run.state != StateSuspectEmpty {
		t.Fatalf("replaced root: %s", run.state)
	}
	m.check(ctx, run)
	if run.state != StateSuspectEmpty {
		t.Fatalf("replaced root after a check: %s", run.state)
	}
	must(t, os.RemoveAll(f.root))
	must(t, os.Rename(away, f.root))
	m.check(ctx, run)
	if run.state != StateReady || f.node("d0/a.txt").ID == "" {
		t.Errorf("indexed folder back: %s", run.state)
	}
}

// A listing (or a watcher that misses changes) found an item missing: it
// stays indexed past GoneGrace, until a full scan; seen meanwhile in
// another folder, it keeps its node.
func TestScanDirListedHoldsUntilAFullScan(t *testing.T) {
	f := newMountFixture(t)
	f.write("a/c.txt", "c")
	f.write("b/keep", "k")
	f.write("gone.txt", "g")
	f.full()
	c := f.mustNode("a/c.txt")
	f.grant(c.ID)
	must(t, os.Rename(f.abs("a/c.txt"), f.abs("b/c.txt")))
	must(t, os.Remove(f.abs("gone.txt")))
	must(t, f.sc.ScanDirListed(f.ctx, "a"))
	must(t, f.sc.ScanDirListed(f.ctx, ""))
	f.later(time.Hour)
	must(t, f.sc.FlushGone(f.ctx))
	if f.node("a/c.txt").ID != c.ID || f.node("gone.txt").ID == "" {
		t.Fatal("a listing removed a missing item before the full scan")
	}
	must(t, f.sc.ScanDirListed(f.ctx, "b"))
	if n := f.mustNode("b/c.txt"); n.ID != c.ID || f.grants(c.ID) != 1 {
		t.Errorf("move seen by listings, late: id %s (was %s)", n.ID, c.ID)
	}
	f.full()
	if f.node("gone.txt").ID != "" {
		t.Error("the full scan kept a missing item")
	}
}

// Apply in parts of applyBatch rows gives the same index as in one.
func TestApplyInParts(t *testing.T) {
	old := applyBatch
	applyBatch = 2
	t.Cleanup(func() { applyBatch = old })
	f := newMountFixture(t)
	for _, p := range []string{"d/1", "d/2", "d/3", "d/4", "d/5", "e/x"} {
		f.write(p, p)
	}
	f.full()
	one, five := f.mustNode("d/1"), f.mustNode("d/5")
	f.write("d/2", "changed 2")
	f.write("d/3", "changed 3")
	f.write("d/6", "new")
	f.write("d/7", "new")
	must(t, os.Rename(f.abs("d/1"), f.abs("e/1")))
	must(t, os.Remove(f.abs("d/4")))
	must(t, os.Rename(f.abs("d/5"), f.abs("d/5b")))
	f.full()
	if f.count() != 9 || f.mustNode("e/1").ID != one.ID || f.mustNode("d/5b").ID != five.ID || f.node("d/4").ID != "" {
		t.Errorf("in parts: %d items", f.count())
	}
	parts := splitDiff(Diff{Gone: make([]Indexed, 3), Added: make([]Found, 2), Self: &Entry{}}, 2)
	if len(parts) != 3 || len(parts[0].Gone) != 2 || parts[0].Self != nil || parts[2].Self == nil || len(parts[2].Added) != 1 {
		t.Errorf("splitDiff: %+v", parts)
	}
}

// A first scan (empty index) never looks items up by identity; a later
// one does.
func TestFirstScanSkipsIdentityLookups(t *testing.T) {
	f, m, run, ci, ctx := runFixture(t)
	for _, p := range []string{"a/1", "a/2", "b/3", "c/d/4"} {
		f.write(p, p)
	}
	m.fullScan(ctx, run, false)
	if n := ci.byID.Load(); n != 0 || f.count() != 8 {
		t.Fatalf("first scan: %d identity lookups, %d items", n, f.count())
	}
	must(t, os.Rename(f.abs("a/1"), f.abs("b/1")))
	m.fullScan(ctx, run, false)
	if ci.byID.Load() == 0 {
		t.Error("a later scan did not look the moved item up")
	}
}

// markRunFixture is a space with no trash mark yet (a database updated from
// 0.7), run by a manager with the database, whose saves of the mark fail
// until the returned function lets them through.
func markRunFixture(t *testing.T) (*mfix, *Manager, *mountRun, func(), context.Context) {
	t.Helper()
	f := newMountFixture(t)
	f.unmark()
	f.write("a.txt", "a")
	_, err := f.db.ExecContext(f.ctx, `CREATE TRIGGER fail_mark BEFORE UPDATE OF trash_mark ON mounts
		BEGIN SELECT RAISE(ABORT, 'database is locked'); END`)
	must(t, err)
	back := func() {
		_, err := f.db.ExecContext(f.ctx, `DROP TRIGGER fail_mark`)
		must(t, err)
	}
	m := NewManager(ManagerConfig{DB: f.db, MountsDir: f.mounts, DataDir: f.data, CheckEvery: 20 * time.Millisecond})
	run := &mountRun{id: f.spaceID, cfg: f.cfg(), index: f.idx, row: mountRow{q: f.q, spaceID: f.spaceID},
		done: make(chan struct{}), req: make(chan bool, 1)}
	m.mounts[run.id] = run
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return f, m, run, back, ctx
}

// A trash mark that could not be given as a full scan began is given again
// while that scan waits for the instance's turn (another space's scan may
// last hours), not once the scan is over (review of #357, point C).
func TestManagerGivesTheMarkWhileTheScanWaitsItsTurn(t *testing.T) {
	f, m, run, back, ctx := markRunFixture(t)
	m.full <- struct{}{} // another space's full scan holds the turn
	done := make(chan struct{})
	go func() { defer close(done); m.fullScan(ctx, run, false) }()
	waitFor(t, 5*time.Second, "a first try to give the mark", func() bool {
		run.mu.Lock()
		defer run.mu.Unlock()
		return !run.marked.IsZero()
	})
	if mark := f.cfg().TrashMark; mark != "" {
		t.Fatalf("mark saved through a failing database: %q", mark)
	}
	back()
	waitFor(t, 5*time.Second, "the mark given while the scan waits its turn", func() bool { return f.cfg().TrashMark != "" })
	<-m.full // the other scan ends
	<-done
	run.mu.Lock()
	sp := run.sp
	run.mu.Unlock()
	if sp.trashMark() != f.cfg().TrashMark {
		t.Fatalf("mark of the space %q, saved %q", sp.trashMark(), f.cfg().TrashMark)
	}
	if _, err := sp.Trash(f.ctx, Ref{Path: "a.txt"}, "b1"); err != nil {
		t.Errorf("Trash once the mark is given = %v", err)
	}
}

// The same during the scan itself: its progress saves (Scanner.Save, every
// ProgressEvery) give the mark again once CheckEvery has passed.
func TestManagerGivesTheMarkAtAScanProgressSave(t *testing.T) {
	f, m, run, back, ctx := markRunFixture(t)
	sp, err := m.attach(ctx, run)
	must(t, err)
	m.giveMark(ctx, run, sp) // as the scan begins: it fails
	if sp.trashMark() != "" {
		t.Fatal("mark given through a failing database")
	}
	back()
	time.Sleep(30 * time.Millisecond) // CheckEvery since the try
	run.scanner.Save(run.scanner.Progress())
	if sp.trashMark() == "" || sp.trashMark() != f.cfg().TrashMark {
		t.Fatalf("after a progress save: mark of the space %q, saved %q; want one, saved", sp.trashMark(), f.cfg().TrashMark)
	}
}
