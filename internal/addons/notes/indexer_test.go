package notes

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon/addontest"
)

// The registry stops the Host before it calls Addon.Stop: an import that
// commits in between kicks the indexer on a host that runs nothing. The
// registry then starts the same Addon again: its indexer must run.
func TestIndexerRunsAfterAKickOnAStoppingHost(t *testing.T) {
	e := newEnv(t)
	e.h.Stop()
	e.a.kickIndexer() // the kick of an import that commits during the stop
	if err := e.a.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	h2 := &addontest.Host{AddonID: ID, Database: e.db, Accounts: e.h.Accounts, Levels: e.h.Levels, Files: e.h.Files, Clock: e.h.Clock}
	if err := e.a.Start(t.Context(), h2); err != nil { // the same Addon, as the registry does
		t.Fatal(err)
	}
	e.h = h2
	if _, err := e.importDirect(alex, false, many(t, 5, "s")); err != nil {
		t.Fatal(err)
	}
	e.a.kickIndexer() // as the import handler does
	if s := e.indexState(); s.queued != 0 {
		t.Fatalf("after a restart of the same Addon, %d notes stay queued", s.queued)
	}
	e.mustBeWhole()
	if got := e.found(alex, "s4"); len(got) != 1 {
		t.Errorf("s4 = %v", got)
	}
}

// A kick that comes just after the indexer decided to stop starts a new
// indexer: two imports one after the other, the second committed at the
// very moment the indexer of the first returns.
func TestIndexerKickAsItStops(t *testing.T) {
	e := newEnv(t)
	if _, err := e.importDirect(alex, false, many(t, 3, "a")); err != nil {
		t.Fatal(err)
	}
	var once atomic.Bool
	indexerStopped = func() {
		if !once.CompareAndSwap(false, true) {
			return
		}
		if _, err := e.importDirect(camille, false, many(t, 3, "b")); err != nil {
			t.Error(err)
		}
		e.a.kickIndexer()
	}
	defer func() { indexerStopped = nil }()
	e.a.kickIndexer()
	if !once.Load() {
		t.Fatal("the indexer never stopped")
	}
	if s := e.indexState(); s.queued != 0 {
		t.Fatalf("the kick at the stop was lost: %d notes stay queued", s.queued)
	}
	e.mustBeWhole()
	if got := e.found(camille, "b2"); len(got) != 1 {
		t.Errorf("camille b2 = %v", got)
	}
}

// A batch fails again and again (a busy database, a full disk): the
// indexer never gives up, waits 5 s doubled up to 5 min, and warns in the
// log at the first failure, then no more often than every 5 min.
func TestIndexerNeverGivesUp(t *testing.T) {
	e := newEnv(t)
	var log bytes.Buffer
	e.h.Log = &log
	if _, err := e.importDirect(alex, false, many(t, 5, "g")); err != nil {
		t.Fatal(err)
	}
	const failures = 8
	var failed atomic.Int32
	f := func(q string) error {
		if strings.Contains(q, "FROM a_notes_index_gone ORDER BY seq") && failed.Add(1) <= failures {
			return errors.New("database is locked (test)")
		}
		return nil
	}
	failQuery.Store(&f)
	defer failQuery.Store(nil)
	var waits []time.Duration
	defer func(s func(context.Context, time.Duration) bool) { indexSleep = s }(indexSleep)
	indexSleep = func(_ context.Context, d time.Duration) bool { waits = append(waits, d); return true }
	e.a.kickIndexer()
	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second,
		80 * time.Second, 160 * time.Second, 5 * time.Minute, 5 * time.Minute}
	if len(waits) != len(want) {
		t.Fatalf("waits = %v, want %v", waits, want)
	}
	for i := range want {
		if waits[i] != want[i] {
			t.Fatalf("waits = %v, want %v", waits, want)
		}
	}
	if s := e.indexState(); s.queued != 0 {
		t.Fatalf("the indexer gave up: %d notes stay queued", s.queued)
	}
	e.mustBeWhole()
	// Failures 1, 7 (315 s after the first warning) and 8 (300 s after).
	if n := strings.Count(log.String(), "notes index: a batch failed"); n != 3 {
		t.Errorf("%d warnings, want 3:\n%s", n, log.String())
	}
}

// The addon stops while the indexer waits after an error: it returns, and
// the next start indexes the queue.
func TestIndexerWaitEndsWithTheAddon(t *testing.T) {
	e := newEnv(t)
	if _, err := e.importDirect(alex, false, many(t, 2, "c")); err != nil {
		t.Fatal(err)
	}
	f := func(q string) error {
		if strings.Contains(q, "FROM a_notes_index_gone ORDER BY seq") {
			return errors.New("database is locked (test)")
		}
		return nil
	}
	failQuery.Store(&f)
	defer failQuery.Store(nil)
	defer func(s func(context.Context, time.Duration) bool) { indexSleep = s }(indexSleep)
	indexSleep = func(context.Context, time.Duration) bool { return false } // ctx ended
	e.a.kickIndexer()
	failQuery.Store(nil)
	if s := e.indexState(); s.queued != 2 {
		t.Fatalf("state = %+v", s)
	}
	if err := e.a.Start(t.Context(), e.h); err != nil {
		t.Fatal(err)
	}
	e.mustBeWhole()
}
