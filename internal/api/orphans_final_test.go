package api

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// Tests added by the mutation run of the final check of the orphan sweep.
// Their values are written out, not taken from the constants of
// orphans.go: a changed constant must fail them.

// TestSweepGraceIsOneDay: an object nothing names goes after 24 hours, not
// before.
func TestSweepGraceIsOneDay(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	young, old := orphanKey(1), orphanKey(2)
	e.put(young, 23*time.Hour)
	e.put(old, 25*time.Hour)
	st := e.srv.sweepOrphans(t.Context())
	if st.Seen != 2 || st.Recent != 1 || st.Deleted != 1 || st.Held != "" {
		t.Fatalf("sweep = %+v, want 1 recent kept and 1 deleted", st)
	}
	e.wantKept(young)
	e.wantGone(old)
}

// TestSweepKeepsAThumbnailBeingStored: a thumbnail this process is writing
// is not an orphan yet, however old its object looks; once stored, only
// the database decides.
func TestSweepKeepsAThumbnailBeingStored(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	k := storage.ThumbPrefix + orphanKey(1)
	e.put(k, 48*time.Hour)
	e.srv.previews.setStoring([]string{k}, true)
	if st := e.srv.sweepOrphans(t.Context()); st.Queued != 1 || st.Deleted != 0 {
		t.Fatalf("sweep while it is stored = %+v, want it kept as queued", st)
	}
	e.wantKept(k)
	e.srv.previews.setStoring([]string{k}, false)
	if st := e.srv.sweepOrphans(t.Context()); st.Deleted != 1 {
		t.Fatalf("sweep once it is stored and named by nothing = %+v, want it deleted", st)
	}
	e.wantGone(k)
}

// TestSweepOneTourAtATime: a tour that starts while another runs returns
// at once, says so, and deletes nothing; the first tour is not disturbed.
func TestSweepOneTourAtATime(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	orphan := orphanKey(1)
	e.put(orphan, 48*time.Hour)
	var once sync.Once
	var second orphanStats
	e.st.after = func(ctx context.Context, _ string) error {
		once.Do(func() {
			res := make(chan orphanStats, 1)
			go func() { res <- e.srv.sweepOrphans(ctx) }()
			select {
			case second = <-res:
			case <-time.After(5 * time.Second):
				t.Error("a second tour waits for the first instead of returning")
			}
		})
		return nil
	}
	first := e.srv.sweepOrphans(t.Context())
	if second.Held != "a sweep is already running" || second.Deleted != 0 || second.Seen != 0 {
		t.Errorf("second tour = %+v, want held as already running, nothing seen or deleted", second)
	}
	if first.Held != "" || first.Deleted != 1 {
		t.Errorf("first tour = %+v, want 1 deleted and not held", first)
	}
	e.wantGone(orphan)
}

// TestSweepEveryMarksTheStorageAtStart: the loop gives the database and
// the storage a token as soon as it starts, before its first tour (an hour
// later here), so that a copy of the database taken before the start no
// longer matches the storage.
func TestSweepEveryMarksTheStorageAtStart(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		e.srv.SweepOrphansEvery(ctx, time.Hour, time.Hour)
		close(done)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for e.settingsRows()["orphan_sweep_token"] == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	tok := e.settingsRows()["orphan_sweep_token"]
	if tok == "" {
		t.Fatal("no token in the database after the start")
	}
	got, err := os.ReadFile(e.path(docMarkerKey))
	if err != nil {
		t.Fatalf("no marker in the storage after the start: %v", err)
	}
	if string(got) != tok {
		t.Errorf("marker = %q, database token = %q, want them equal", got, tok)
	}
}
