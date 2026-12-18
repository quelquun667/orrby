package storagemove

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

type freezeOutcome int

const (
	freezeAgain freezeOutcome = iota // back to the catch-up, then a new freeze
	freezeOver                       // switched, paused, failed, awaiting approval or cancelled
)

// freeze closes the gate, copies the last keys, writes the marker and
// switches in one transaction. Every way out of freezing thaws the gate and
// gives the heavy slot back (A11, B2: the defers).
func (e *Engine) freeze(ctx context.Context, r *run, missStreak *int) freezeOutcome {
	if e.hooks.beforeFreeze != nil {
		e.hooks.beforeFreeze()
	}
	e.freezes.Add(1)
	// 0. The heavy slot, gate still open: a preview holding it while it
	// waits for the gate would otherwise make every freeze fail (B2).
	release, err := e.h.HeavySlot(ctx)
	if err != nil {
		return freezeOver
	}
	defer release()
	// 1.
	if !e.setState(ctx, r.move, CatchingUp, Freezing, "", "") {
		return freezeOver
	}
	// 2.
	thaw, err := e.h.Holder().Freeze(ctx, e.t.freezeWait)
	if err != nil {
		e.log().Warn("storage move: the freeze gave up", "err", err)
		return e.unfreeze(ctx, r, true)
	}
	defer thaw()
	frozenAt := time.Now()
	// 3. The last pass, announced keys first, bounded.
	r.mu.Lock()
	r.frozen, r.frozenSet, r.absent = true, nil, map[string]bool{}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.frozen = false
		r.mu.Unlock()
	}()
	pctx, cancel := context.WithTimeout(ctx, e.t.lastPass)
	res, err := e.pass(pctx, r, true)
	timedOut := pctx.Err() != nil
	cancel()
	r.mu.Lock()
	pause, failKey := r.pause, r.failKey
	r.pause, r.dbErr = "", nil
	r.mu.Unlock()
	switch {
	case failKey != "":
		e.fail(ctx, r, Freezing)
		return freezeOver
	case res.stopped:
		return freezeOver // a cancel: the gate opens by the defer
	case ctx.Err() != nil:
		return freezeOver
	case err != nil || timedOut || pause != "":
		// A database error (SQLITE_BUSY...) or a storage that stopped
		// answering: never failed here, the catch-up meets it again (B10).
		e.log().Warn("storage move: the last pass under the freeze stopped", "err", err, "timedOut", timedOut, "pause", pause)
		return e.unfreeze(ctx, r, true)
	}
	if err := e.verifyFrozen(ctx, r); err != nil {
		return e.unfreeze(ctx, r, true)
	}
	m, err := e.h.Queries().GetOpenStorageMove(ctx)
	if err != nil || State(m.State) != Freezing {
		return freezeOver
	}
	if NeedApproval(m.ProblemsCount, m.ProblemsAccepted) {
		thaw()
		e.writeProgress(ctx, r, true)
		e.setState(ctx, m.ID, Freezing, AwaitingApproval, "", "")
		return freezeOver
	}
	// 4. The marker, with the current token (écart 9).
	token, err := e.h.SweepToken(ctx)
	if err == nil && token != "" {
		err = e.h.WriteSweepMarker(ctx, r.target, token)
	}
	if err != nil {
		e.log().Warn("storage move: write the sweep marker", "err", err)
		return e.unfreeze(ctx, r, true)
	}
	// 4b. The fence on the source, the old storage to be (D-1): a switch
	// whose fence is not written does not switch.
	fence, err := e.writeFence(ctx, r.source, m.ID, frozenAt, token)
	if err != nil {
		e.log().Warn("storage move: write the fence on the source", "err", err)
		return e.unfreeze(ctx, r, true)
	}
	if e.hooks.beforeSwitch != nil {
		e.hooks.beforeSwitch()
	}
	// 5. and 6.
	switch e.switchTx(ctx, r, m, thaw, fence) {
	case switchDone:
		*missStreak = 0
		e.afterSwitch(ctx, m)
		return freezeOver
	case switchMissing:
		// Nothing missed before: not counted; again in a row: counted, so
		// a key that always comes back ends in a pause, never a loop.
		*missStreak++
		return e.unfreeze(ctx, r, *missStreak > 1)
	case switchVault:
		thaw()
		e.writeProgress(ctx, r, true)
		e.pauseFor(ctx, r.move, Freezing, "vault_locked")
		return freezeOver
	case switchGone:
		return freezeOver
	}
	*missStreak = 0
	return e.unfreeze(ctx, r, true)
}

// unfreeze goes back from freezing to the catch-up, counting a freeze given
// up when counted: the row's count and the state change in one write.
func (e *Engine) unfreeze(ctx context.Context, r *run, counted bool) freezeOutcome {
	add := int64(0)
	if counted {
		add = 1
	}
	n, err := e.h.Queries().UnfreezeStorageMove(ctx, store.UnfreezeStorageMoveParams{Counted: add, Now: e.now(), ID: r.move})
	if err != nil {
		e.log().Error("storage move: back to the catch-up", "err", err)
		return freezeOver
	}
	if n != 1 {
		return freezeOver
	}
	r.freezeTries.Add(add)
	e.writeProgress(ctx, r, true)
	return freezeAgain
}

// verifyFrozen checks the keys copied under the freeze, one Stat each
// (fewer than ReadyToFreeze lets through); a key missing or short is
// dropped, so the check in the transaction finds it.
func (e *Engine) verifyFrozen(ctx context.Context, r *run) error {
	r.mu.Lock()
	set := append([]item(nil), r.frozenSet...)
	r.mu.Unlock()
	for _, it := range set {
		info, err := r.target.Stat(ctx, it.key)
		if err == nil && info.Size == it.size {
			continue
		}
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		if err := e.dropKey(ctx, r, it.key, it.size); err != nil {
			return err
		}
	}
	return nil
}

type switchOutcome int

const (
	switchFailed  switchOutcome = iota // rolled back: counted as a freeze given up
	switchDone                         // committed, the Holder set
	switchMissing                      // the check found a key not copied: rolled back
	switchVault                        // a key of the vault cannot be read: paused (A12)
	switchGone                         // the row is no longer freezing (a cancel won)
)

// switchTx is step 5 of the freeze: the check that nothing is missing,
// then the settings, the secrets and the row, in one transaction; then
// step 6, the Holder set from Select, as at start.
func (e *Engine) switchTx(ctx context.Context, r *run, m store.StorageMove, thaw func(), fence string) switchOutcome {
	src, err := ParseLocation(m.SourceKind, m.SourceJson)
	if err != nil {
		return switchFailed
	}
	dst, err := ParseLocation(m.TargetKind, m.TargetJson)
	if err != nil {
		return switchFailed
	}
	// The secrets are read before BEGIN.
	vault := e.h.Vault()
	var tAccess, tSecret, oAccess, oSecret secrets.Value
	if dst.Kind == storage.KindS3 {
		if tAccess, err = vault.Get(ctx, storage.SecretS3TargetAccessKey); err == nil {
			tSecret, err = vault.Get(ctx, storage.SecretS3TargetSecretKey)
		}
	}
	if err == nil && src.Kind == storage.KindS3 {
		if oAccess, err = vault.Get(ctx, storage.SecretS3AccessKey); err == nil {
			oSecret, err = vault.Get(ctx, storage.SecretS3SecretKey)
		}
	}
	if err != nil {
		e.log().Error("storage move: read the S3 keys for the switch", "err", err)
		return switchVault
	}
	// The first half of the check of the switch (B1), before BEGIN: no call
	// to a storage is made with SQLite's write lock held, where a slow S3
	// would make every other write of the database wait, then fail after
	// busy_timeout.
	present, err := e.statAnnounced(ctx, r)
	if err != nil {
		e.log().Warn("storage move: ask the source for the announced keys", "err", err)
		return switchFailed
	}
	if present {
		e.log().Info("storage move: a key announced under the freeze has its object on the source; one more pass")
		return switchMissing
	}
	if e.hooks.beforeBegin != nil {
		e.hooks.beforeBegin()
	}
	if l, ok := e.h.(StorageLocker); ok {
		unlock := l.LockStorage()
		defer unlock()
	}
	// Asked before BEGIN IMMEDIATE, so that the check of the switch (B1) stays
	// the first thing the transaction does (#352).
	if cause := inflight.Cause(ctx); cause != nil {
		e.log().Warn("storage move: the request ended before the switch", "err", cause)
		return switchFailed
	}
	tx, err := e.h.DB().BeginTx(ctx, nil)
	if err != nil {
		e.log().Warn("storage move: begin the switch", "err", err)
		return switchFailed
	}
	e.txOpen(true)
	defer func() {
		_ = tx.Rollback()
		e.txOpen(false)
	}()
	q := e.h.Queries().WithTx(tx)
	// The check that nothing is missing (B1): no commit of another can come
	// in any more. It reads the database only.
	if list, err := e.missingInTx(ctx, q, r); err != nil || list != "" {
		if err != nil {
			e.log().Warn("storage move: the check of the switch", "err", err)
			return switchFailed
		}
		e.log().Info("storage move: a key not copied came under the freeze; one more pass", "list", list)
		return switchMissing
	}
	before, err := readS3Location(ctx, q, currentS3Settings)
	if err != nil {
		return switchFailed
	}
	set := func(k, v string) error { return q.SetSetting(ctx, store.SetSettingParams{Key: k, Value: v}) }
	steps := []func() error{
		func() error { return set(storage.SettingKind, dst.Kind) },
		func() error { return set(storage.SettingOldKind, src.Kind) },
	}
	if dst.Kind == storage.KindS3 {
		vals := [5]string{dst.Endpoint, dst.Region, dst.Bucket, dst.Prefix, strconv.FormatBool(dst.PathStyle)}
		for i, n := range currentS3Settings {
			steps = append(steps, func() error { return set(n, vals[i]) })
		}
	} else {
		for _, n := range currentS3Settings {
			steps = append(steps, func() error { _, err := q.DeleteSetting(ctx, n); return err })
		}
	}
	if src.Kind == storage.KindS3 {
		vals := [5]string{before.Endpoint, before.Region, before.Bucket, before.Prefix, strconv.FormatBool(before.PathStyle)}
		for i, n := range oldS3Settings {
			steps = append(steps, func() error { return set(n, vals[i]) })
		}
		steps = append(steps,
			func() error { return vault.PutTx(ctx, tx, storage.SecretS3OldAccessKey, oAccess) },
			func() error { return vault.PutTx(ctx, tx, storage.SecretS3OldSecretKey, oSecret) })
	}
	if dst.Kind == storage.KindS3 {
		steps = append(steps,
			func() error { return vault.PutTx(ctx, tx, storage.SecretS3AccessKey, tAccess) },
			func() error { return vault.PutTx(ctx, tx, storage.SecretS3SecretKey, tSecret) },
			func() error { _, err := vault.DeletePrefixTx(ctx, tx, "s3.target."); return err })
	} else {
		steps = append(steps, func() error { _, err := vault.DeletePrefixTx(ctx, tx, "s3.default."); return err })
	}
	for _, step := range steps {
		if err := step(); err != nil {
			e.log().Error("storage move: write the switch", "err", err)
			return switchFailed
		}
	}
	n, err := q.SetStorageMoveSwitched(ctx, store.SetStorageMoveSwitchedParams{Now: nullNow(e.now()), FenceName: fence, ID: m.ID})
	if err != nil {
		return switchFailed
	}
	if n != 1 {
		return switchGone
	}
	if e.hooks.beforeCommit != nil {
		if err := e.hooks.beforeCommit(tx); err != nil {
			return switchFailed
		}
	}
	err = tx.Commit()
	e.txOpen(false)
	if err != nil {
		e.log().Error("storage move: commit the switch", "err", err)
		return switchFailed
	}
	// 6. The same code as at start; the writes that waited get it.
	st, status, err := e.h.Factory().Select(ctx, e.h.Queries(), vault, filepath.Join(e.h.DataDir(), "files"))
	if err != nil || status.State != storage.StateReady {
		e.log().Error("storage move: the new storage is not ready after the switch", "err", err, "state", status.State)
		if st == nil {
			st, status = storage.Unavailable{State: storage.StateMisconfigured}, storage.Status{Kind: dst.Kind, State: storage.StateMisconfigured}
		}
	}
	e.h.Holder().Set(st, status)
	thaw()
	e.writeProgress(ctx, r, true)
	seconds := max(e.now()-m.StartedAt, 0)
	e.audit(ctx, 0, audit.StorageMoveSwitched, map[string]any{
		"from": src.Kind, "to": dst.Kind, "objects": r.doneObjects.Load(), "bytes": r.doneBytes.Load(),
		"seconds": seconds, "problems": m.ProblemsAccepted,
	})
	e.log().Info("storage move: switched", "from", src.Kind, "to", dst.Kind, "objects", r.doneObjects.Load())
	return switchDone
}

// txOpen tells the tests whether the switch's transaction is open.
func (e *Engine) txOpen(open bool) {
	if e.hooks.switchTx != nil {
		e.hooks.switchTx(open)
	}
}

// missingInTx is the check of step 5, inside the transaction, with no call
// to a storage: the list of the first key a Missing* query still finds (""
// for none), the announced keys first. A key ValidKey refuses, a key this
// freeze found absent from the source (r.absent: the last pass or
// statAnnounced; nothing can write it under the freeze) and an announced
// key are passed over.
func (e *Engine) missingInTx(ctx context.Context, q *store.Queries, r *run) (string, error) {
	for _, l := range lists {
		after := ""
		for {
			items, err := l.fetch(ctx, q, r.move, after, 1)
			if err != nil {
				return "", err
			}
			if len(items) == 0 {
				break
			}
			k := items[0].key
			r.mu.Lock()
			absent := r.absent[k]
			r.mu.Unlock()
			if storage.ValidKey(k) && !absent && items[0].queued {
				// Announced after statAnnounced read the announced keys
				// (every key it read is in r.absent, or it ended the switch
				// before BEGIN), so announced under the freeze, gate closed
				// since its start. Passed over without asking the source:
				// - an upload intent (upload_intents): its finish names the
				//   key before it writes (internal/api beginStoring), and
				//   every write to the storage waits for the gate (the
				//   paths G1 to G10 of the 1.10.0 contract). Its object is
				//   not on the source: after the switch the write goes to
				//   the new storage; after a thaw without a switch, to the
				//   source, where the next pass finds it;
				// - a pending delete (pending_blob_deletes): its object may
				//   be on the source, but the delete queue erases it once
				//   nothing names it (BlobKeyInUse), and a table that names
				//   it is checked by its own list below: the key is passed
				//   here only, never put in r.absent.
				// Without this, each upload begun during the freeze made it
				// fail (C2b of the 1.10.0 trial: 10 freezes given up in 14 s
				// under an upload every 500 ms).
				absent = true
			}
			if storage.ValidKey(k) && !absent {
				return l.name, nil
			}
			after = k
		}
	}
	return "", nil
}

// statAnnounced is the first half of the check of the switch, before BEGIN
// and after the last pass under the freeze: every announced key not copied
// and not yet found absent is asked to the source. true: one has its object
// there, a key to copy (one more pass, without opening the transaction). An
// error of the source fails this switch (counted, never a loss).
func (e *Engine) statAnnounced(ctx context.Context, r *run) (bool, error) {
	q := e.h.Queries()
	after := ""
	for {
		keys, err := q.StorageMoveMissingQueued(ctx, store.StorageMoveMissingQueuedParams{Limit: e.t.page, After: after, MoveID: r.move})
		if err != nil {
			return false, err
		}
		for _, k := range keys {
			r.mu.Lock()
			known := r.absent[k]
			r.mu.Unlock()
			if known || !storage.ValidKey(k) {
				continue
			}
			absent, err := announcedAbsent(ctx, r, k)
			if err != nil {
				return false, err
			}
			if !absent {
				return true, nil
			}
		}
		if int64(len(keys)) < e.t.page {
			return false, nil
		}
		after = keys[len(keys)-1]
	}
}

// announcedAbsent tells whether an announced key has no object on the
// source (r.source, the storage in use until the switch), and notes it with
// those the last pass found absent. Never called with the switch's
// transaction open.
func announcedAbsent(ctx context.Context, r *run, key string) (bool, error) {
	_, err := r.source.Stat(ctx, key)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		r.mu.Lock()
		r.absent[key] = true
		r.mu.Unlock()
		return true, nil
	case err != nil:
		return false, err
	}
	return false, nil
}

// afterSwitch is step 7 and 8: the targeted cleanup (D4) and the aborted
// uploads of the two S3. Idempotent: it runs again after a restart.
func (e *Engine) afterSwitch(ctx context.Context, m store.StorageMove) {
	after := ""
	for {
		keys, err := e.h.Queries().StorageMoveUnnamedKeys(ctx, store.StorageMoveUnnamedKeysParams{MoveID: m.ID, After: after, Limit: e.t.page})
		if err != nil {
			e.log().Error("storage move: list the keys nothing names", "err", err)
			return
		}
		if len(keys) > 0 {
			if err := e.h.QueueDeletes(ctx, keys); err != nil {
				e.log().Error("storage move: queue the keys nothing names", "err", err)
				return
			}
		}
		if int64(len(keys)) < e.t.page {
			break
		}
		after = keys[len(keys)-1]
	}
	age := storage.StaleUploadAge(0)
	if cur, _ := e.h.Holder().Current(); cur != nil {
		if s3, ok := cur.(*storage.S3); ok {
			_, _ = s3.AbortStale(ctx, age)
		}
	}
	if old, err := e.oldStorage(ctx); err == nil {
		if s3, ok := old.(*storage.S3); ok {
			_, _ = s3.AbortStale(ctx, age)
		}
	}
	e.mu.Lock()
	e.cleaned[m.ID] = true
	e.mu.Unlock()
}

// cleanTarget is the cancel: once the copies are over (the pass waits for
// them, A10), it erases from the target the keys of storage_move_keys and
// nothing else, then the marker if it is ours, the target's keys, and
// closes the move. A target that does not answer keeps it cancelling: tried
// again later.
func (e *Engine) cleanTarget(ctx context.Context, m store.StorageMove) time.Duration {
	target, err := e.target(ctx, m)
	if err != nil {
		e.log().Error("storage move: build the target to cancel", "err", err)
		return e.t.cancelRetry
	}
	after := ""
	for {
		rows, err := e.h.Queries().ListStorageMoveKeys(ctx, store.ListStorageMoveKeysParams{MoveID: m.ID, After: after, Limit: e.t.page})
		if err != nil {
			return e.t.cancelRetry
		}
		keys := make([]string, len(rows))
		for i, k := range rows {
			keys[i] = k.ObjectKey
		}
		if err := deleteKeys(ctx, target, keys); err != nil {
			e.log().Warn("storage move: erase the copies from the target", "err", err)
			return e.t.cancelRetry
		}
		if int64(len(rows)) < e.t.page {
			break
		}
		after = rows[len(rows)-1].ObjectKey
	}
	if token, err := e.h.SweepToken(ctx); err == nil && token != "" && markerHolds(ctx, target, token) {
		if err := target.Delete(ctx, MarkerKey); err != nil {
			return e.t.cancelRetry
		}
	}
	// A fence written by a switch that did not happen, on the source still
	// in use: one small object that is no key, removed if it can be.
	if cur, _ := e.h.Holder().Current(); cur != nil {
		if f, ok := cur.(storage.Fencer); ok {
			_ = f.DeleteFence(ctx, fenceName(m.ID))
		}
	}
	if _, err := e.h.Vault().DeletePrefix(ctx, "s3.target."); err != nil {
		e.log().Warn("storage move: forget the target's keys", "err", err)
		return e.t.cancelRetry
	}
	if err := e.dropKeys(ctx, m.ID); err != nil {
		return e.t.cancelRetry
	}
	if _, err := e.h.Queries().SetStorageMoveEnded(ctx, store.SetStorageMoveEndedParams{
		State: string(Cancelled), Now: nullNow(e.now()), ID: m.ID, FromState: string(Cancelling),
	}); err != nil {
		return e.t.cancelRetry
	}
	e.log().Info("storage move: cancelled")
	return 0
}

// markerHolds tells whether the marker on st holds token (ours).
func markerHolds(ctx context.Context, st storage.Storage, token string) bool {
	obj, err := st.Open(ctx, MarkerKey)
	if err != nil {
		return false
	}
	defer func() { _ = obj.Close() }()
	b, err := io.ReadAll(io.LimitReader(obj, 256))
	return err == nil && strings.TrimSpace(string(b)) == token
}

// batchDeleter is a storage that deletes many keys in one request.
type batchDeleter interface {
	DeleteBatch(ctx context.Context, keys []string) error
}

// deleteKeys deletes keys from st, one by one or by batch; a key absent is
// no error.
func deleteKeys(ctx context.Context, st storage.Storage, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	if b, ok := st.(batchDeleter); ok {
		return b.DeleteBatch(ctx, keys)
	}
	for _, k := range keys {
		if err := st.Delete(ctx, k); err != nil {
			return err
		}
	}
	return nil
}

// dropKeys deletes the move's rows of storage_move_keys, by chunks.
func (e *Engine) dropKeys(ctx context.Context, id int64) error {
	for {
		n, err := e.h.Queries().DeleteStorageMoveKeysChunk(ctx, store.DeleteStorageMoveKeysChunkParams{MoveID: id, Limit: 10_000})
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
	}
}
