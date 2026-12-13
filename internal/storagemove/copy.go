package storagemove

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/storage"
)

// item is a key a Missing* query found: its size (-1 unknown) and sum
// ("" unknown). queued: announced (upload_intents, pending_blob_deletes),
// so its object may not exist.
type item struct {
	key    string
	size   int64
	sha256 string
	queued bool
}

// run is one stretch of the copy of a move, from a start or a resume to
// the next wait: the source captured at its start (never the Holder) and
// the counters written to the row.
type run struct {
	move   int64
	source storage.Storage
	target storage.Storage

	mu        sync.Mutex
	absent    map[string]bool // announced keys found absent from the source in this freeze's last pass
	pause     string          // a verdict asked for a pause, with this reason
	failKey   string          // a verdict failed the move on this key
	failWhy   string
	dbErr     error
	frozen    bool   // copying under the freeze
	frozenSet []item // copied under the freeze, checked after the last pass
	verifyBad map[string]int

	doneObjects, doneBytes   atomic.Int64
	totalObjects, totalBytes atomic.Int64
	passes, freezeTries      atomic.Int64
	inARow                   atomic.Int64 // objects failed in a row, across the workers
	lastWrite                time.Time
}

func (r *run) halted() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pause != "" || r.failKey != "" || r.dbErr != nil
}

func (r *run) setPause(reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pause == "" {
		r.pause = reason
	}
}

func (r *run) setFail(key, why string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failKey == "" {
		r.failKey, r.failWhy = key, why
	}
}

func (r *run) setDBErr(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.dbErr == nil {
		r.dbErr = err
	}
}

// outcome is what one try of a copy came to.
type outcome struct {
	copied  bool
	skipped bool // nothing to copy: deleted meanwhile, or announced and never written
	bytes   int64
	problem *ProblemFacts
}

func problem(side Side, kind ProblemKind) outcome {
	return outcome{problem: &ProblemFacts{Side: side, Kind: kind}}
}

// copyItem copies one object, trying again as ProblemVerdict says.
func (e *Engine) copyItem(ctx context.Context, r *run, it item) outcome {
	for attempt := 1; ; attempt++ {
		o := e.copyOnce(ctx, r, it)
		if o.problem == nil {
			if o.copied {
				r.inARow.Store(0)
			}
			return o
		}
		p := *o.problem
		p.Attempts = attempt
		if p.Kind == ProblemRefused || (p.Side == SideTarget) {
			p.FailuresInARow = int(r.inARow.Add(1))
		} else {
			p.FailuresInARow = int(r.inARow.Load())
		}
		switch ProblemVerdict(p) {
		case VerdictList:
			e.listProblem(ctx, r, it.key, p.Kind)
			return o
		case VerdictPause:
			if p.Kind == ProblemDiskFull {
				r.setPause("disk_full")
			} else {
				r.setPause("outage")
			}
			return o
		case VerdictFail:
			why := "target_refused"
			switch {
			case p.Side == SideTarget && p.Kind != ProblemRefused:
				why = "target_mismatch"
			case p.Side == SideSource:
				why = "source_refused"
			}
			r.setFail(it.key, why)
			return o
		}
		if ctx.Err() != nil || r.halted() {
			return o
		}
		wait := e.t.backoff[min(attempt, len(e.t.backoff))-1]
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return o
		case <-t.C:
		}
	}
}

// gone tells whether nothing names nor announces key any more (A4): it
// was deleted rightly during the copy (trash emptied, history pruned).
func (e *Engine) gone(ctx context.Context, key string) bool {
	refs, err := e.h.Queries().BlobKeyRefs(ctx, sql.NullString{String: key, Valid: true})
	return err == nil && refs.InUse == 0 && refs.Queued == 0
}

// copyOnce is one try: open on the source, write to the target with the
// size announced, check the size and the sum, record the key.
func (e *Engine) copyOnce(ctx context.Context, r *run, it item) outcome {
	obj, err := r.source.Open(ctx, it.key)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		if it.queued {
			r.mu.Lock()
			r.absent[it.key] = true
			r.mu.Unlock()
			return outcome{skipped: true}
		}
		if e.gone(ctx, it.key) {
			return outcome{skipped: true}
		}
		return problem(SideSource, ProblemMissing)
	case err != nil:
		if ctx.Err() == nil && e.gone(ctx, it.key) {
			return outcome{skipped: true}
		}
		return problem(SideSource, ProblemRefused)
	}
	defer func() { _ = obj.Close() }()
	size := obj.Info().Size
	if it.size >= 0 && size != it.size {
		// Listed, and copied as it is: the target gets the source's bytes.
		e.listProblem(ctx, r, it.key, ProblemMismatch)
	}
	sum := sha256.New()
	rd := storage.SizedReader(io.TeeReader(obj, sum), size)
	var n int64
	if cp, ok := r.target.(storage.CheckedPutter); ok {
		n, err = cp.PutChecked(ctx, it.key, rd, size)
	} else {
		n, err = r.target.Put(ctx, it.key, rd)
	}
	switch {
	case errors.Is(err, syscall.ENOSPC):
		e.unwrite(ctx, r, it.key)
		return problem(SideTarget, ProblemDiskFull)
	case err != nil:
		// An S3 cut by a stop may have stored the object before it failed.
		e.unwrite(ctx, r, it.key)
		return problem(SideTarget, ProblemRefused)
	case n != size:
		e.unwrite(ctx, r, it.key)
		return problem(SideTarget, ProblemMismatch)
	}
	if it.sha256 != "" && hex.EncodeToString(sum.Sum(nil)) != it.sha256 {
		e.listProblem(ctx, r, it.key, ProblemMismatch)
	}
	// Noted even when the loop's context has just ended (a stop of the
	// server): the object is on the target, and a cancel erases only what
	// storage_move_keys names (R2). Without it, a stop between the Put and
	// this line left an object nothing erased (the thumbnail left on the
	// target after a cancel in the 1.10.0 trial).
	nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), noteTimeout)
	err = e.h.Queries().InsertStorageMoveKey(nctx, store.InsertStorageMoveKeyParams{
		MoveID: r.move, ObjectKey: it.key, Size: size,
	})
	cancel()
	if err != nil {
		e.unwrite(ctx, r, it.key)
		r.setDBErr(err)
		return outcome{}
	}
	r.doneObjects.Add(1)
	r.doneBytes.Add(size)
	if it.size < 0 {
		r.totalBytes.Add(size) // a thumbnail: its size is known now
	}
	if r.frozen {
		e.frozenCopies.Add(1)
		r.mu.Lock()
		r.frozenSet = append(r.frozenSet, item{key: it.key, size: size})
		r.mu.Unlock()
	}
	return outcome{copied: true, bytes: size}
}

// noteTimeout bounds the writes a copy finishes after the loop's context
// ended: the note of a key copied, the removal of a copy not noted.
const noteTimeout = 10 * time.Second

// unwrite removes from the target an object this copy may have left there
// without noting it (a Put that failed after the object landed, a note
// that failed). Before the switch the target holds only the move's copies,
// and this key has no row in storage_move_keys (the Missing* queries
// return only keys without one): nothing is lost, and a cancel finds on
// the target only what it erases. A failure is logged; the key is copied
// again by a later pass, which replaces it.
func (e *Engine) unwrite(ctx context.Context, r *run, key string) {
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), noteTimeout)
	defer cancel()
	if err := r.target.Delete(dctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) {
		e.log().Warn("storage move: remove a copy not noted from the target", "err", err)
	}
}

// listProblem lists a source problem once (the count goes up only for a
// key not listed yet), in one transaction.
func (e *Engine) listProblem(ctx context.Context, r *run, key string, kind ProblemKind) {
	k := "source_missing"
	if kind == ProblemMismatch {
		k = "source_mismatch"
	}
	err := e.inTx(ctx, func(q *store.Queries) error {
		n, err := q.InsertStorageMoveProblem(ctx, store.InsertStorageMoveProblemParams{
			MoveID: r.move, ObjectKey: key, Kind: k, Now: e.now(),
		})
		if err != nil || n == 0 {
			return err
		}
		return q.AddStorageMoveProblem(ctx, store.AddStorageMoveProblemParams{UpdatedAt: e.now(), ID: r.move})
	})
	if err != nil {
		r.setDBErr(err)
	}
}

// inTx runs fn in a transaction (BEGIN IMMEDIATE: the database's DSN).
func (e *Engine) inTx(ctx context.Context, fn func(q *store.Queries) error) error {
	// The engine's own loop context never ends with a request: the question
	// is asked like every write transaction does (#352).
	if err := inflight.Cause(ctx); err != nil {
		return err
	}
	tx, err := e.h.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(e.h.Queries().WithTx(tx)); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// writeProgress writes the counters to the row, at most every
// progressEvery unless forced.
func (e *Engine) writeProgress(ctx context.Context, r *run, force bool) {
	now := e.h.Now()
	r.mu.Lock()
	if !force && now.Sub(r.lastWrite) < e.t.progressEvery {
		r.mu.Unlock()
		return
	}
	r.lastWrite = now
	r.mu.Unlock()
	done := r.doneObjects.Load()
	total := max(r.totalObjects.Load(), done)
	doneBytes := r.doneBytes.Load()
	totalBytes := max(r.totalBytes.Load(), doneBytes)
	if err := e.h.Queries().SetStorageMoveProgress(ctx, store.SetStorageMoveProgressParams{
		DoneObjects: done, DoneBytes: doneBytes, TotalObjects: total, TotalBytes: totalBytes,
		Passes: r.passes.Load(), UpdatedAt: now.Unix(), ID: r.move,
	}); err != nil {
		e.log().Warn("storage move: write the progress", "err", err)
	}
	e.sample(r.move, doneBytes)
}

// fail ends the move in failed, naming the key.
func (e *Engine) fail(ctx context.Context, r *run, from State) {
	r.mu.Lock()
	key, why := r.failKey, r.failWhy
	r.mu.Unlock()
	e.writeProgress(ctx, r, true)
	if e.setState(ctx, r.move, from, Failed, why, key) {
		details := map[string]any{"reason": why}
		if storage.ValidKey(key) {
			details["key"] = key
		}
		e.audit(ctx, 0, audit.StorageMoveFailed, details)
		e.log().Error("storage move: failed", "reason", why, "key", key)
	}
}

// pauseFor pauses the move with a reason (the engine's pause).
func (e *Engine) pauseFor(ctx context.Context, id int64, from State, reason string) {
	if e.setState(ctx, id, from, Paused, reason, "") {
		e.audit(ctx, 0, audit.StorageMovePaused, map[string]any{"reason": reason})
		e.log().Warn("storage move: paused", "reason", reason)
	}
}
