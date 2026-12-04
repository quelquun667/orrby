package notes

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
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

// walBytes is the size of the WAL of the file database db.
func walBytes(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	var file string
	if err := db.QueryRowContext(t.Context(), `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&file); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(file + "-wal")
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

// The import and each batch of the indexer empty the WAL after their
// commit: the next write of the server does not copy them under its lock.
func TestImportAndBatchesCheckpoint(t *testing.T) {
	e := envOn(t, openFile(t))
	if _, err := e.importDirect(alex, false, many(t, 300, "k")); err != nil {
		t.Fatal(err)
	}
	if w := walBytes(t, e.db); w != 0 {
		t.Errorf("WAL after the import = %d bytes, want 0", w)
	}
	if n, err := indexBatch(t.Context(), e.db); err != nil || n == 0 {
		t.Fatalf("batch = %d, %v", n, err)
	}
	if w := walBytes(t, e.db); w != 0 {
		t.Errorf("WAL after a batch = %d bytes, want 0", w)
	}
	if err := indexAll(t.Context(), e.db); err != nil {
		t.Fatal(err)
	}
	e.mustBeWhole()
}

// A long reader (an export) holds the WAL: the checkpoint gives up after
// checkpointWait, not the 5 s of the busy_timeout of the server, during
// which it would hold the write lock; no error, and the busy_timeout of
// the connection is set back.
func TestCheckpointBesideALongReader(t *testing.T) {
	db := openFile(t)
	e := envOn(t, db)
	if _, err := e.importDirect(alex, false, many(t, 50, "r")); err != nil {
		t.Fatal(err)
	}
	reader, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	// A read transaction: a bare BEGIN is deferred (_txlock applies to the
	// transactions of database/sql only).
	if _, err := reader.ExecContext(t.Context(), `BEGIN DEFERRED`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := reader.QueryRowContext(t.Context(), `SELECT count(*) FROM a_notes_notes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE a_notes_notes SET title = 'x' WHERE id = (SELECT min(id) FROM a_notes_notes)`); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	if err := checkpoint(t.Context(), db); err != nil {
		t.Fatalf("checkpoint beside a reader: %v", err)
	}
	if took := time.Since(t0); took > 2*time.Second {
		t.Errorf("the checkpoint waited %v for the reader, want about %v", took, checkpointWait)
	}
	_, _ = reader.ExecContext(t.Context(), `ROLLBACK`)
	_ = reader.Close()
	db.SetMaxIdleConns(1)
	db.SetMaxOpenConns(1) // the connection the checkpoint used, or one as fresh
	var wait int
	if err := db.QueryRowContext(t.Context(), `PRAGMA busy_timeout`).Scan(&wait); err != nil {
		t.Fatal(err)
	}
	if wait != 5000 {
		t.Errorf("busy_timeout after the checkpoint = %d, want 5000", wait)
	}
}

// An indexer of an earlier start that ends late, on its cancelled context,
// never clears the flag of the indexer the next start runs.
func TestOldIndexerLeavesTheNewFlag(t *testing.T) {
	e := newEnv(t)
	// Queued notes: the old indexer ends on its context, by the deferred
	// clearing, not by the stop it decides under the lock.
	if _, err := e.importDirect(alex, false, many(t, 3, "g")); err != nil {
		t.Fatal(err)
	}
	e.a.mu.Lock()
	old := e.a.indexGen
	e.a.mu.Unlock()
	e.a.newIndexGen()
	e.a.mu.Lock()
	e.a.indexing = true // the indexer of the new start runs
	e.a.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	e.a.runIndexer(ctx, e.h, old)
	e.a.mu.Lock()
	defer e.a.mu.Unlock()
	if !e.a.indexing {
		t.Error("an indexer of an earlier start cleared the flag of the next one")
	}
}

// checkIndex compares the index with the notes (rank 1): it fails while a
// note waits for the indexer, and passes once the indexer has run.
func TestCheckIndexSeesAQueuedNote(t *testing.T) {
	e := newEnv(t)
	if _, err := e.importDirect(alex, false, many(t, 3, "q")); err != nil {
		t.Fatal(err)
	}
	if err := checkIndex(t.Context(), e.db); err == nil {
		t.Fatal("the check passed with queued notes: it does not compare the index with the notes")
	}
	if err := indexAll(t.Context(), e.db); err != nil {
		t.Fatal(err)
	}
	if err := checkIndex(t.Context(), e.db); err != nil {
		t.Fatalf("after the indexer: %v", err)
	}
}
