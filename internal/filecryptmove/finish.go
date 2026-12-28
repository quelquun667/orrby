package filecryptmove

import (
	"context"
	"errors"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
)

// clearLot: the rows of earlier passes removed per statement.
const clearLot = 500

// cleanup runs at Boot and at the start of each pass (Start, Resume,
// Retry, Approve): the promotions a stop cut are finished, then every
// temporary is removed (a temporary is not a key: List, AbortStale and the
// orphan sweep never see it), then the rows of the earlier passes.
func (e *Engine) cleanup(ctx context.Context, raw storage.RawObjects, row store.FilesCrypt) error {
	if err := e.cleanInflight(ctx, raw); err != nil {
		return err
	}
	guards := e.guardsOf(ctx, raw, row.PassID)
	temps, err := listTemps(ctx, raw, guards)
	if err != nil {
		return err
	}
	// A version refused is logged and counted kept, never fatal (R3): the
	// temporary itself (no version) must go, or the cleanup fails.
	var kept int64
	refused := map[string]bool{}
	for _, t := range temps {
		err := raw.DeleteTemp(ctx, t.Key, t.VersionID)
		switch {
		case err == nil, errors.Is(err, storage.ErrNotFound):
		case t.VersionID == "":
			return err
		default:
			e.log().Warn("files encryption: a version of a temporary is kept", "key", t.Key, "version", t.VersionID, "err", err)
			kept++
			refused[t.Key] = true
		}
	}
	for k := range refused {
		if err := raw.DeleteTemp(ctx, k, ""); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
	}
	if kept > 0 {
		// Read again: cleanInflight above wrote the progress.
		cur, err := e.h.Queries().GetFilesCrypt(ctx)
		if err == nil && inPass(filecrypt.State(cur.State)) {
			pr := e.progressOf(cur)
			pr.add(ctx, 0, 0, 0, kept)
			pr.flush(ctx, true)
		}
	}
	if err := raw.AbortTemps(ctx); err != nil {
		return err
	}
	q := e.h.Queries()
	for {
		n, err := q.ClearFilesCryptKeysChunk(ctx, store.ClearFilesCryptKeysChunkParams{PassID: row.PassID, Limit: clearLot})
		if err != nil {
			return err
		}
		m, err := q.ClearFilesCryptProblemsChunk(ctx, store.ClearFilesCryptProblemsChunkParams{PassID: row.PassID, Limit: clearLot})
		if err != nil {
			return err
		}
		if n < clearLot && m < clearLot {
			e.log().Info("files encryption: the temporaries of the pass were removed", "temporaries", len(temps), "versionsKept", kept)
			return nil
		}
	}
}

// currentTemps lists the temporaries a key reads now, with no version
// (storage.s3Raw).
type currentTemps interface {
	ListCurrentTemps(ctx context.Context) ([]storage.TempObject, error)
}

// listTemps: every version of the temporaries when the guards let a version
// go; else only the current ones, with no version (each delete leaves a
// marker, and the versions kept are not tried again at every cleanup).
func listTemps(ctx context.Context, raw storage.RawObjects, guards storage.BucketGuards) ([]storage.TempObject, error) {
	if versionsGo(guards) {
		return raw.ListTemps(ctx)
	}
	if c, ok := raw.(currentTemps); ok {
		return c.ListCurrentTemps(ctx)
	}
	all, err := raw.ListTemps(ctx)
	if err != nil {
		return nil, err
	}
	seen, out := map[string]bool{}, all[:0]
	for _, t := range all {
		if !seen[t.Key] {
			seen[t.Key] = true
			out = append(out, storage.TempObject{Key: t.Key})
		}
	}
	return out, nil
}

// cleanInflight finishes the lines of files_crypt_inflight (B-B12): the
// key in the target form and its version no longer the one noted, the
// promotion took place: the temporary and the version replaced go. Else
// only the temporary goes (the round handles the key again). A locked ring
// cannot tell: the lines wait. The keys are never noted done here.
func (e *Engine) cleanInflight(ctx context.Context, raw storage.RawObjects) error {
	q := e.h.Queries()
	lines, err := q.ListFilesCryptInflight(ctx)
	if err != nil || len(lines) == 0 {
		return err
	}
	ring := e.h.Crypt().Ring()
	if ring == nil {
		return nil
	}
	cur, _ := ring.Current()
	st := e.h.Crypt().State()
	row, err := q.GetFilesCrypt(ctx)
	if err != nil {
		return err
	}
	pr := e.progressOf(row)
	guards := e.guardsOf(ctx, raw, row.PassID)
	for _, l := range lines {
		old := l.OldVersion
		obj, err := raw.GetRaw(ctx, l.ObjectKey)
		switch {
		case errors.Is(err, storage.ErrNotFound):
			old = ""
		case err != nil:
			return err
		default:
			first, _, werr := e.window(ctx, obj)
			_ = obj.Body.Close()
			if werr != nil {
				return werr
			}
			k := filecrypt.Classify(first, obj.Size, ring)
			target := (st == filecrypt.StateEncrypting && k.Class == filecrypt.Ours && k.KeyID == cur) ||
				(st == filecrypt.StateDecrypting && k.Class == filecrypt.Plain)
			if !target || obj.VersionID == l.OldVersion {
				old = "" // not promoted: the version noted is the object itself
			}
		}
		if err := e.finishLine(ctx, raw, guards, pr, l.PassID, l.ObjectKey, old, l.TempVersion); err != nil {
			return err
		}
	}
	pr.flush(ctx, true)
	return nil
}

// finish ends the pass (B-B1, B-B10): under Holder.Freeze, a last tour of
// the inventory; a key to rewrite opens the gate again for a normal round
// (nothing is rewritten under the freeze). Else, still frozen: problems
// pause, or the row goes on/off, then Crypt.SetState, the unfinished
// uploads aborted (towards on), the gate opens, the key leaves the vault
// (towards off). A freeze that fails is tried again after
// FinishFreezeRetry, with no count and no pause.
func (e *Engine) finish(ctx context.Context, raw storage.RawObjects, row store.FilesCrypt) time.Duration {
	if e.cut("finish", "") {
		return 0
	}
	if err := e.cleanInflight(ctx, raw); err != nil {
		if ctx.Err() == nil {
			e.log().Warn("files encryption: finish the promotions before the end", "err", err)
		}
		return e.t.FinishFreezeRetry
	}
	e.finishFreezes.Add(1)
	thaw, err := e.h.Holder().Freeze(ctx, e.t.FreezeWait)
	if err != nil {
		if ctx.Err() == nil {
			e.log().Info("files encryption: the end of the pass waits for the writes", "err", err)
		}
		return e.t.FinishFreezeRetry
	}
	defer thaw()
	reopen, err := e.lastTour(ctx, raw, row)
	if err != nil {
		if ctx.Err() == nil {
			e.log().Warn("files encryption: the last tour", "err", err)
		}
		return e.t.FinishFreezeRetry
	}
	if reopen {
		thaw()
		e.poke()
		return 0
	}
	q := e.h.Queries()
	cur, err := q.GetFilesCrypt(ctx)
	if err != nil {
		return e.t.FinishFreezeRetry
	}
	if cur.State != row.State || cur.PassID != row.PassID || cur.Paused != 0 {
		return 0 // an action came first
	}
	from := filecrypt.State(cur.State)
	blocking, err := q.CountFilesCryptBlocking(ctx, cur.PassID)
	if err != nil {
		return e.t.FinishFreezeRetry
	}
	var left int64
	if from == filecrypt.StateDecrypting {
		if _, left, err = e.unapproved(ctx, q, cur.PassID); err != nil {
			return e.t.FinishFreezeRetry
		}
	}
	next, err := filecrypt.Next(status(cur), filecrypt.Event{Kind: filecrypt.EvPassDone, Blocking: blocking, Unapproved: left})
	if err != nil {
		return 0
	}
	if next.Paused {
		thaw()
		e.autoPause(ctx, filecrypt.PauseProblems)
		return 0
	}
	// This write decides the end: once the row says on/off, the end below
	// has to run, as nothing runs it again at the next start. A context that
	// ends between the commit and the answer makes the driver answer
	// ctx.Err() for a row it wrote (modernc.org/sqlite, #171), so the write
	// does not take ctx's end; busy_timeout still bounds it.
	n, err := q.FinishFilesCryptPassUnpaused(context.WithoutCancel(ctx), store.FinishFilesCryptPassUnpausedParams{To: string(next.State), Now: e.now(), From: cur.State, PassID: cur.PassID})
	if err != nil {
		return e.t.FinishFreezeRetry
	}
	if n != 1 {
		return 0 // a pause (or another action) came first: it is kept
	}
	e.h.Crypt().SetState(next.State)
	if next.State == filecrypt.StateOn {
		e.abortStale(ctx)
	}
	thaw()
	if e.cut("finished", "") {
		return 0 // a stop here: Boot removes the files key left behind
	}
	// The row says on/off now: its end is written whatever ctx does, or a
	// stop at this point would leave the files key in the vault for good.
	e.finished(context.WithoutCancel(ctx), from, cur, cur.ProblemsCount)
	return 0
}

// lastTour is the last tour of the inventory, under the freeze: a key not
// handled yet with an object reopens; a key without its object is noted
// missing unless gone or only announced; a missing key whose object is
// there now leaves the problems and reopens; a missing key still absent but
// gone or only announced now leaves the problems.
func (e *Engine) lastTour(ctx context.Context, raw storage.RawObjects, row store.FilesCrypt) (bool, error) {
	q := e.h.Queries()
	for _, list := range e.lists() {
		after := ""
		for {
			page, err := list(ctx, q, row.PassID, after)
			if err != nil {
				return false, err
			}
			for _, en := range page {
				after = en.key
				if en.key == "" {
					continue
				}
				obj, err := raw.GetRaw(ctx, en.key)
				if errors.Is(err, storage.ErrNotFound) {
					if _, err := e.absent(ctx, row, en.key); err != nil {
						return false, err
					}
					continue
				}
				if err != nil {
					return false, err
				}
				_ = obj.Body.Close()
				return true, nil
			}
			if int64(len(page)) < e.t.PassLot {
				break
			}
		}
	}
	reopen, after := false, ""
	for {
		keys, err := q.ListFilesCryptMissingProblems(ctx, store.ListFilesCryptMissingProblemsParams{PassID: row.PassID, After: after, Limit: e.t.PassLot})
		if err != nil {
			return false, err
		}
		for _, k := range keys {
			after = k
			obj, err := raw.GetRaw(ctx, k)
			switch {
			case err == nil:
				_ = obj.Body.Close()
				reopen = true // the object is back: the round handles it
			case !errors.Is(err, storage.ErrNotFound):
				return false, err
			default:
				// Still absent: the problem stays unless the key is gone
				// or only announced now (B-B1, as absent decides).
				still, err := e.stillMissing(ctx, k)
				if err != nil {
					return false, err
				}
				if still {
					continue
				}
			}
			err = e.h.InTx(ctx, func(q *store.Queries) error {
				n, err := q.DeleteFilesCryptProblem(ctx, store.DeleteFilesCryptProblemParams{PassID: row.PassID, ObjectKey: k})
				if err != nil || n != 1 {
					return err
				}
				return q.DecFilesCryptProblems(ctx, 1)
			})
			if err != nil {
				return false, err
			}
		}
		if int64(len(keys)) < e.t.PassLot {
			return reopen, nil
		}
	}
}

// finished writes the end of a pass from the state from: the journal line
// and, towards off, the files key removed from the vault.
func (e *Engine) finished(ctx context.Context, from filecrypt.State, row store.FilesCrypt, problems int64) {
	details := map[string]any{"objects": row.ObjectsDone, "bytes": row.BytesDone, "problems": problems, "seconds": seconds(row, e.now())}
	e.log().Info("files encryption: the pass ended", "direction", direction(from), "objects", row.ObjectsDone, "bytes", row.BytesDone,
		"problems", problems, "seconds", details["seconds"], "keyId", row.KeyID)
	if from == filecrypt.StateDecrypting {
		if row.KeyID != "" {
			if err := e.h.Vault().Delete(ctx, "files.key."+row.KeyID); err != nil {
				e.log().Warn("files encryption: remove the files key", "err", err)
			}
		}
		e.mu.Lock()
		details["approved"] = e.approved[row.PassID]
		delete(e.approved, row.PassID)
		e.mu.Unlock()
		details["reason"] = ""
		e.audit(ctx, audit.StorageFilesDecryptionFinished, details)
		return
	}
	details["versionsRemoved"] = row.VersionsRemoved
	details["versionsKept"] = row.VersionsKept
	e.audit(ctx, audit.StorageFilesEncryptionFinished, details)
}

func seconds(row store.FilesCrypt, now int64) int64 {
	if !row.StartedAt.Valid {
		return 0
	}
	return max(now-row.StartedAt.Int64, 0)
}
