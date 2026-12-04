package notes

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// The text index of the notes an import writes is made after its commit
// (owner's decision, 2026-12-04): the import marks them in
// a_notes_index_queue, and the indexer below indexes them in small batches,
// each in a short transaction of its own, so that the other writes of the
// server pass between two batches. Search finds an imported note once its
// batch is committed. The triggers of migration 00005 keep the index right
// at every moment: a queued note is simply not in it.

// Bounds of one batch of the indexer: at most indexBatchNotes notes, and no
// more text than indexBatchBytes, unless a single note is larger.
var (
	indexBatchNotes       = 200
	indexBatchBytes int64 = 2 << 20
)

// indexPause is the rest between two batches, longer than the longest sleep
// of SQLite's busy handler (100 ms), so that a write waiting for the lock
// takes it before the next batch.
var indexPause = 120 * time.Millisecond

// indexRetry is the wait before the indexer tries again after an error (a
// lock held longer than busy_timeout, a full disk), doubled at each error
// in a row up to indexRetryMax. The indexer never gives up while the addon
// runs: the queued notes stay out of search until they are indexed.
// indexWarnEvery bounds the warnings of a lasting failure.
var (
	indexRetry     = 5 * time.Second
	indexRetryMax  = 5 * time.Minute
	indexWarnEvery = 5 * time.Minute
)

// deferIndex makes the triggers queue the notes tx writes instead of
// indexing them, until the end of tx: call it in the transaction of an
// import, and indexLater after the end of tx, then kick the indexer.
func deferIndex(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO a_notes_index_defer (one) VALUES (1)`)
	return err
}

// indexNow ends deferIndex, in the same transaction: the mark is never
// committed.
func indexNow(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM a_notes_index_defer`)
	return err
}

// kickIndexer starts the indexer, unless it runs already: then it goes on
// once more when it would stop, so that the notes queued meanwhile are not
// left waiting. One indexer at a time for the addon.
//
// The indexer belongs to a generation: Start opens a new one, so that a
// kick lost on a stopping host (the registry stops the host before
// Addon.Stop, and Go then runs nothing) never leaves the flags set for the
// next start of the same Addon.
func (a *Addon) kickIndexer() {
	a.mu.Lock()
	h := a.host
	if h == nil {
		a.mu.Unlock()
		return
	}
	if a.indexing {
		a.indexAgain = true
		a.mu.Unlock()
		return
	}
	a.indexing, a.indexAgain = true, false
	gen := a.indexGen
	a.mu.Unlock()
	h.Go("notes.index", func(ctx context.Context) { a.runIndexer(ctx, h, gen) })
}

// newIndexGen forgets the indexer of an earlier start: called by Start,
// before its kick.
func (a *Addon) newIndexGen() {
	a.mu.Lock()
	a.indexGen++
	a.indexing, a.indexAgain = false, false
	a.mu.Unlock()
}

// indexerStopped, when set (tests), runs once an indexer has decided to
// stop and cleared its flag, before it returns.
var indexerStopped func()

// runIndexer indexes the queue until it is empty and nothing was kicked
// meanwhile, or ctx ends (the addon stops: the queue waits for the next
// start). An error never ends it: it waits, longer each time (indexRetry
// doubled up to indexRetryMax), and tries again.
func (a *Addon) runIndexer(ctx context.Context, h addon.Host, gen uint64) {
	// The flag is cleared on every way out, but only for its generation:
	// an indexer of an earlier start never clears the flag of a later one.
	stopped := false
	defer func() {
		if stopped {
			return
		}
		a.mu.Lock()
		if a.indexGen == gen {
			a.indexing, a.indexAgain = false, false
		}
		a.mu.Unlock()
	}()
	r := retrier{wait: indexRetry}
	for {
		if err := indexAll(ctx, h.DB()); err != nil {
			if ctx.Err() != nil || !r.fail(ctx, h, err) {
				return
			}
			continue
		}
		r = retrier{wait: indexRetry}
		// Decide to stop and clear the flag under the same lock: a kick
		// that comes after it starts a new indexer, none is lost.
		a.mu.Lock()
		if a.indexGen != gen || !a.indexAgain {
			if a.indexGen == gen {
				a.indexing = false
			}
			stopped = true
			a.mu.Unlock()
			if indexerStopped != nil {
				indexerStopped()
			}
			return
		}
		a.indexAgain = false
		a.mu.Unlock()
	}
}

// retrier is the wait of the indexer after errors in a row: indexRetry,
// doubled at each error up to indexRetryMax, and a warning in the log at
// the first error, then no more often than every indexWarnEvery of
// waiting.
type retrier struct {
	wait, sinceWarn time.Duration
	failed          int
}

// fail logs err when it is time to, then waits; false when ctx ended.
func (r *retrier) fail(ctx context.Context, h addon.Host, err error) bool {
	r.failed++
	if r.failed == 1 || r.sinceWarn >= indexWarnEvery {
		h.Logger().Warn("notes index: a batch failed, the indexer tries again",
			"error", err.Error(), "failures", r.failed, "next_try_in", r.wait.String())
		r.sinceWarn = 0
	}
	if !indexSleep(ctx, r.wait) {
		return false
	}
	r.sinceWarn += r.wait
	r.wait = min(2*r.wait, indexRetryMax)
	return true
}

// indexSleep waits d, or less when ctx ends: false then. Tests replace it.
var indexSleep = func(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// indexAll runs batches until none is left, resting indexPause between two.
// The rest comes only when more is left.
func indexAll(ctx context.Context, db *sql.DB) error {
	for {
		n, err := indexBatch(ctx, db)
		if err != nil || n == 0 {
			return err
		}
		var more bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM a_notes_index_gone)
			OR EXISTS (SELECT 1 FROM a_notes_index_queue)`).Scan(&more); err != nil || !more {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(indexPause):
		}
	}
}

// indexBatch runs one batch in its own transaction and returns the number
// of rows it took. The values kept for a 'delete' go first, all of them,
// before any queued note is indexed: a 'delete' sent after the new values
// of the same note were indexed would remove those too.
func indexBatch(ctx context.Context, db *sql.DB) (int, error) {
	var n int
	err := inTx(ctx, db, func(tx *sql.Tx) error {
		var err error
		if n, err = purgeGone(ctx, tx); err != nil || n > 0 {
			return err
		}
		n, err = indexQueued(ctx, tx)
		return err
	})
	if err == nil && n > 0 {
		err = checkpoint(ctx, db)
	}
	return n, err
}

// checkpointWait is the busy_timeout of the connection while it
// checkpoints: short, because a TRUNCATE checkpoint holds the write lock
// while it waits for the readers (an export) to end.
var checkpointWait = 250 * time.Millisecond

// checkpoint copies the WAL into the database and empties it, after the
// commit of an import and of each batch of the indexer. Without it, the
// WAL grows by the whole import and its index (2 GiB for 240 MiB of
// notes), and the next write of the server that runs into the automatic
// checkpoint copies it under the write lock: 10.6 s of wait measured for
// another write, 1.7 s with it. A busy database (a reader that does not
// end within checkpointWait) is no error: the checkpoint is left to the
// next one.
func checkpoint(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	var wait int64
	if err := conn.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&wait); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA busy_timeout = `+strconv.FormatInt(checkpointWait.Milliseconds(), 10)); err != nil {
		return err
	}
	// Set back even when ctx ended: the connection goes back to the pool.
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA busy_timeout = `+strconv.FormatInt(wait, 10))
	}()
	var busy, log, done int64
	err = conn.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &log, &done)
	if err != nil && isBusy(err) {
		return nil
	}
	return err
}

// isBusy tells a database busy or locked.
func isBusy(err error) bool {
	m := err.Error()
	return strings.Contains(m, "SQLITE_BUSY") || strings.Contains(m, "database is locked") ||
		strings.Contains(m, "SQLITE_LOCKED") || strings.Contains(m, "database table is locked")
}

// purgeGone sends to the index the 'delete' of the oldest values kept in
// a_notes_index_gone, one batch of them, and forgets them.
func purgeGone(ctx context.Context, tx *sql.Tx) (int, error) {
	last, n, err := batchEnd(ctx, tx, `SELECT seq, bytes FROM a_notes_index_gone ORDER BY seq LIMIT ?`)
	if err != nil || n == 0 {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO a_notes_search (a_notes_search, rowid, title, body, owner_id)
		SELECT 'delete', note_id, title, body, owner_id FROM a_notes_index_gone WHERE seq <= ? ORDER BY seq`, last); err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM a_notes_index_gone WHERE seq <= ?`, last)
	return n, err
}

// indexQueued indexes one batch of the queued notes, by id, and takes them
// out of the queue.
func indexQueued(ctx context.Context, tx *sql.Tx) (int, error) {
	last, n, err := batchEnd(ctx, tx, `SELECT q.note_id, COALESCE(n.body_bytes, 0)
		FROM a_notes_index_queue q LEFT JOIN a_notes_notes n ON n.id = q.note_id ORDER BY q.note_id LIMIT ?`)
	if err != nil || n == 0 {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO a_notes_search (rowid, title, body, owner_id)
		SELECT n.id, n.title, n.body, n.owner_id FROM a_notes_index_queue q JOIN a_notes_notes n ON n.id = q.note_id
		WHERE q.note_id <= ? ORDER BY q.note_id`, last); err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM a_notes_index_queue WHERE note_id <= ?`, last)
	return n, err
}

// batchEnd reads the rows of query (key, bytes, in the order of the key, at
// most indexBatchNotes) and returns the key of the last one a batch takes:
// it stops before the text goes over indexBatchBytes, but takes one row at
// least.
func batchEnd(ctx context.Context, tx *sql.Tx, query string) (last int64, n int, err error) {
	rows, err := tx.QueryContext(ctx, query, indexBatchNotes)
	if err != nil {
		return 0, 0, err
	}
	var total int64
	for rows.Next() {
		var key, bytes int64
		if err := rows.Scan(&key, &bytes); err != nil {
			_ = rows.Close()
			return 0, 0, err
		}
		if n > 0 && total+bytes > indexBatchBytes {
			break
		}
		last, total = key, total+bytes
		n++
	}
	return last, n, cmpErr(rows.Err(), rows.Close())
}
