package notes

import (
	"context"
	"database/sql"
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
// lock held longer than busy_timeout), indexRetries times at most; the
// next import or start tries again.
var (
	indexRetry   = 5 * time.Second
	indexRetries = 5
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
	a.indexing = true
	a.mu.Unlock()
	h.Go("notes.index", func(ctx context.Context) { a.runIndexer(ctx, h) })
}

// runIndexer indexes the queue until it is empty and nothing was kicked
// meanwhile, or ctx ends (the addon stops: the queue waits for the next
// start).
func (a *Addon) runIndexer(ctx context.Context, h addon.Host) {
	defer func() {
		a.mu.Lock()
		a.indexing, a.indexAgain = false, false
		a.mu.Unlock()
	}()
	for {
		if err := indexAll(ctx, h.DB()); err != nil {
			if ctx.Err() != nil {
				return
			}
			h.Logger().Warn("notes index: a batch failed", "error", err.Error())
			if !a.retryIndex(ctx, h) {
				return
			}
		}
		a.mu.Lock()
		again := a.indexAgain
		a.indexAgain = false
		a.mu.Unlock()
		if !again {
			return
		}
	}
}

// retryIndex waits and indexes again after an error, indexRetries times at
// most; false when it gave up or ctx ended.
func (a *Addon) retryIndex(ctx context.Context, h addon.Host) bool {
	for range indexRetries {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(indexRetry):
		}
		err := indexAll(ctx, h.DB())
		if err == nil {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		h.Logger().Warn("notes index: a batch failed", "error", err.Error())
	}
	return false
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
	return n, err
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
