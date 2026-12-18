package storagemove

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// errVault is a key of the vault that cannot be read.
var errVault = errors.New("storagemove: a key of the vault cannot be read")

// list is one Missing* query: a page of keys after after.
type list struct {
	name  string
	fetch func(ctx context.Context, q *store.Queries, move int64, after string, limit int64) ([]item, error)
}

// lists are the Missing* queries in the order of a pass: the announced
// keys first (A6, B1), then the five tables.
var lists = []list{
	{"queued", func(ctx context.Context, q *store.Queries, move int64, after string, limit int64) ([]item, error) {
		keys, err := q.StorageMoveMissingQueued(ctx, store.StorageMoveMissingQueuedParams{Limit: limit, After: after, MoveID: move})
		items := make([]item, len(keys))
		for i, k := range keys {
			items[i] = item{key: k, size: -1, queued: true}
		}
		return items, err
	}},
	{"nodes", func(ctx context.Context, q *store.Queries, move int64, after string, limit int64) ([]item, error) {
		rows, err := q.StorageMoveMissingNodes(ctx, store.StorageMoveMissingNodesParams{After: after, MoveID: move, Limit: limit})
		items := make([]item, len(rows))
		for i, r := range rows {
			items[i] = item{key: r.ObjectKey.String, size: r.Size, sha256: r.Sha256}
		}
		return items, err
	}},
	{"thumbnails", func(ctx context.Context, q *store.Queries, move int64, after string, limit int64) ([]item, error) {
		keys, err := q.StorageMoveMissingThumbnails(ctx, store.StorageMoveMissingThumbnailsParams{After: after, MoveID: move, Limit: limit})
		items := make([]item, len(keys))
		for i, k := range keys {
			items[i] = item{key: k, size: -1}
		}
		return items, err
	}},
	{"node_events", func(ctx context.Context, q *store.Queries, move int64, after string, limit int64) ([]item, error) {
		rows, err := q.StorageMoveMissingNodeEvents(ctx, store.StorageMoveMissingNodeEventsParams{After: after, MoveID: move, Limit: limit})
		items := make([]item, len(rows))
		for i, r := range rows {
			items[i] = item{key: r.ObjectKey.String, size: r.Size}
		}
		return items, err
	}},
	{"history_blobs", func(ctx context.Context, q *store.Queries, move int64, after string, limit int64) ([]item, error) {
		rows, err := q.StorageMoveMissingHistoryBlobs(ctx, store.StorageMoveMissingHistoryBlobsParams{After: after, MoveID: move, Limit: limit})
		items := make([]item, len(rows))
		for i, r := range rows {
			items[i] = item{key: r.ObjectKey, size: r.Size, sha256: toString(r.Sha256)}
		}
		return items, err
	}},
	{"addon_blobs", func(ctx context.Context, q *store.Queries, move int64, after string, limit int64) ([]item, error) {
		rows, err := q.StorageMoveMissingAddonBlobs(ctx, store.StorageMoveMissingAddonBlobsParams{After: after, MoveID: move, Limit: limit})
		items := make([]item, len(rows))
		for i, r := range rows {
			items[i] = item{key: r.ObjectKey, size: r.Size, sha256: r.Sha256}
		}
		return items, err
	}},
}

// passResult is what a pass found to copy.
type passResult struct {
	found      int
	foundBytes int64
	stopped    bool // a pause or a cancel by a route
}

// pass copies what the database names and storage_move_keys does not.
// Under the freeze it takes no heavy slot (the freeze holds one, B2).
func (e *Engine) pass(ctx context.Context, r *run, frozen bool) (passResult, error) {
	var res passResult
	q := e.h.Queries()
	warned := false
	for _, l := range lists {
		after := ""
		for {
			items, err := l.fetch(ctx, q, r.move, after, e.t.page)
			if err != nil {
				return res, err
			}
			todo := items[:0:0]
			for _, it := range items {
				if !storage.ValidKey(it.key) {
					if !warned {
						e.log().Warn("storage move: a key the storage does not accept is left out")
						warned = true
					}
					continue
				}
				r.mu.Lock()
				skip := r.absent[it.key]
				r.mu.Unlock()
				if !skip {
					todo = append(todo, it)
				}
			}
			if err := e.copyLots(ctx, r, todo, frozen, &res); err != nil {
				return res, err
			}
			if res.stopped || r.halted() {
				return res, r.dbError()
			}
			if int64(len(items)) < e.t.page {
				break
			}
			after = items[len(items)-1].key
		}
		if frozen && e.hooks.lastPassQuery != nil {
			if err := e.hooks.lastPassQuery(l.name); err != nil {
				return res, err
			}
		}
	}
	r.passes.Add(1)
	e.writeProgress(ctx, r, true)
	return res, nil
}

func (r *run) dbError() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dbErr
}

// copyLots copies items by lots: 256 objects or 1 GiB, the first reached;
// an object over 1 GiB is a lot by itself (B11). Each lot takes a heavy
// slot, given back once it is over (écart 6), except under the freeze.
func (e *Engine) copyLots(ctx context.Context, r *run, items []item, frozen bool, res *passResult) error {
	var lot []item
	var lotBytes int64
	flush := func() error {
		if len(lot) == 0 {
			return nil
		}
		err := e.runLot(ctx, r, lot, frozen, res)
		lot, lotBytes = nil, 0
		return err
	}
	for _, it := range items {
		big := it.size > e.t.lotBytes
		if len(lot) > 0 && (big || len(lot) >= e.t.lotObjects || lotBytes+max(it.size, 0) > e.t.lotBytes) {
			if err := flush(); err != nil {
				return err
			}
		}
		if res.stopped || r.halted() {
			return nil
		}
		lot = append(lot, it)
		lotBytes += max(it.size, 0)
		if big {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	return flush()
}

// runLot copies one lot with the workers.
func (e *Engine) runLot(ctx context.Context, r *run, lot []item, frozen bool, res *passResult) error {
	if e.stop.Load() {
		res.stopped = true
		return nil
	}
	if !frozen {
		release, err := e.h.HeavySlot(ctx)
		if err != nil {
			return err
		}
		defer release()
	}
	jobs := make(chan item)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range min(e.t.workers, len(lot)) {
		wg.Go(func() {
			for it := range jobs {
				o := e.copyItem(ctx, r, it)
				if o.copied || o.problem != nil && o.problem.Side == SideSource {
					mu.Lock()
					res.found++
					res.foundBytes += o.bytes
					mu.Unlock()
				}
				e.writeProgress(ctx, r, false)
			}
		})
	}
	for _, it := range lot {
		if e.stop.Load() || r.halted() || ctx.Err() != nil {
			break
		}
		jobs <- it
	}
	close(jobs)
	wg.Wait() // every copy started is over: none ends after the cancel reads the keys (A10)
	if e.stop.Load() {
		res.stopped = true
	}
	if e.hooks.betweenLots != nil {
		e.hooks.betweenLots()
	}
	return ctx.Err()
}

// target builds the move's target: the folder of the files on this disk,
// or the S3 of target_json with the keys of the vault (s3.target.*).
func (e *Engine) target(ctx context.Context, m store.StorageMove) (storage.Storage, error) {
	if e.hooks.target != nil {
		return e.hooks.target, nil
	}
	loc, err := ParseLocation(m.TargetKind, m.TargetJson)
	if err != nil {
		return nil, err
	}
	if loc.Kind != storage.KindS3 {
		return e.h.Factory().Local(e.localRoot())
	}
	return e.buildS3(ctx, loc, storage.SecretS3TargetAccessKey, storage.SecretS3TargetSecretKey, e.h.Factory().S3)
}

// buildS3 builds the S3 of loc with the keys accessName and secretName, by
// build: Factory().S3 for the target, Factory().S3Plain for the old storage.
func (e *Engine) buildS3(ctx context.Context, loc Location, accessName, secretName string,
	build func(storage.S3Config) (*storage.S3, error)) (*storage.S3, error) {
	access, err := e.h.Vault().Get(ctx, accessName)
	if err != nil {
		return nil, errors.Join(errVault, err)
	}
	secret, err := e.h.Vault().Get(ctx, secretName)
	if err != nil {
		return nil, errors.Join(errVault, err)
	}
	return build(loc.s3Config(access, secret))
}

// active runs the copy and the catch-up of an open move until it waits.
func (e *Engine) active(ctx context.Context, m store.StorageMove) time.Duration {
	target, err := e.target(ctx, m)
	if err != nil {
		reason := "outage"
		if errors.Is(err, errVault) || errors.Is(err, secrets.ErrLocked) {
			reason = "vault_locked"
		}
		e.log().Error("storage move: build the target", "err", err)
		e.pauseFor(ctx, m.ID, State(m.State), reason)
		return 0
	}
	source, _ := e.h.Holder().Current()
	keys, err := e.h.Queries().CountStorageMoveKeys(ctx, m.ID)
	if err != nil {
		e.log().Error("storage move: count the keys", "err", err)
		return time.Minute
	}
	r := &run{move: m.ID, source: source, target: target, absent: map[string]bool{}, verifyBad: map[string]int{}}
	r.doneObjects.Store(keys.Objects)
	r.doneBytes.Store(toInt64(keys.Bytes))
	r.totalObjects.Store(m.TotalObjects)
	r.totalBytes.Store(m.TotalBytes)
	r.passes.Store(m.Passes)
	r.freezeTries.Store(m.FreezeTries)
	e.stop.Store(false)
	catchUps := 0
	missStreak := 0
	for {
		if ctx.Err() != nil {
			return 0
		}
		m, err = e.h.Queries().GetOpenStorageMove(ctx)
		if err != nil {
			return time.Minute
		}
		state := State(m.State)
		if state != Copying && state != CatchingUp {
			return 0
		}
		if m.TargetKind == storage.KindLocal {
			left := max(r.totalBytes.Load()-r.doneBytes.Load(), 0)
			need := NeedSpace(left, e.h.ReservedBytes())
			if free, err := e.h.DiskFree(e.localRoot()); err == nil && int64(min(free, 1<<62)) < need { //nolint:gosec // bounded
				e.pauseFor(ctx, m.ID, state, "no_space")
				return 0
			}
		}
		r.absent = map[string]bool{}
		res, err := e.pass(ctx, r, false)
		if done := e.afterPass(ctx, r, state, res, err); done {
			return 0
		}
		if err != nil {
			e.log().Error("storage move: pass", "err", err)
			return 30 * time.Second
		}
		if state == Copying {
			bad, err := e.verifyListing(ctx, r)
			if err != nil {
				e.log().Error("storage move: list the target", "err", err)
				e.pauseFor(ctx, m.ID, state, "outage")
				return 0
			}
			if r.halted() {
				e.fail(ctx, r, state)
				return 0
			}
			if bad == 0 {
				e.setState(ctx, m.ID, Copying, CatchingUp, "", "")
			}
			continue
		}
		catchUps++
		if NeedApproval(m.ProblemsCount, m.ProblemsAccepted) {
			e.setState(ctx, m.ID, CatchingUp, AwaitingApproval, "", "")
			return 0
		}
		switch ReadyToFreeze(FreezeFacts{
			MissingObjects: res.found, MissingBytes: res.foundBytes, Passes: catchUps, FreezeTries: int(r.freezeTries.Load()),
		}) {
		case PauseFreeze:
			e.writeProgress(ctx, r, true)
			e.pauseFor(ctx, m.ID, CatchingUp, "freeze_timeout")
			return 0
		case FreezeNow:
			switch e.freeze(ctx, r, &missStreak) {
			case freezeOver:
				return 0
			case freezeAgain:
				continue
			}
		default:
			if res.found == 0 && !sleep(ctx, e.t.idleCatchUp) {
				return 0
			}
		}
	}
}

// afterPass handles what stopped a pass outside the freeze: true when the
// stretch is over.
func (e *Engine) afterPass(ctx context.Context, r *run, state State, res passResult, err error) bool {
	r.mu.Lock()
	pause, failKey := r.pause, r.failKey
	r.mu.Unlock()
	switch {
	case failKey != "":
		e.fail(ctx, r, state)
		return true
	case pause != "":
		e.writeProgress(ctx, r, true)
		e.pauseFor(ctx, r.move, state, pause)
		return true
	case res.stopped, ctx.Err() != nil:
		e.writeProgress(ctx, r, true)
		return true
	}
	return false
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// verifyListing lists the target: every key of storage_move_keys must be
// there with its size. A key missing or short is dropped from the table,
// so the next pass copies it again; its third failure fails the move. It
// returns how many were dropped.
func (e *Engine) verifyListing(ctx context.Context, r *run) (int, error) {
	l, ok := r.target.(storage.Lister)
	if !ok {
		return 0, storage.ErrNotListable
	}
	seen := map[string]int64{}
	if err := l.List(ctx, func(o storage.Listed) error {
		seen[o.Key] = o.Info.Size
		return nil
	}); err != nil {
		return 0, err
	}
	bad := 0
	after := ""
	for {
		rows, err := e.h.Queries().ListStorageMoveKeys(ctx, store.ListStorageMoveKeysParams{MoveID: r.move, After: after, Limit: e.t.page})
		if err != nil {
			return bad, err
		}
		for _, k := range rows {
			if size, ok := seen[k.ObjectKey]; ok && size == k.Size {
				continue
			}
			if err := e.dropKey(ctx, r, k.ObjectKey, k.Size); err != nil {
				return bad, err
			}
			bad++
		}
		if int64(len(rows)) < e.t.page {
			return bad, nil
		}
		after = rows[len(rows)-1].ObjectKey
	}
}

// dropKey forgets a key the target does not hold whole: copied again by the
// next pass, failed at the third time. The object goes from the target
// first, then the row: a cancel between dropKey and the copy again erases
// only what storage_move_keys names, and the target is left empty (R2). A
// removal that fails keeps the row. Only before the switch, where the target
// holds only the move's copies and the source keeps every object: its two
// callers are verifyListing (state copying) and verifyFrozen (state
// freezing, before the switch's transaction).
func (e *Engine) dropKey(ctx context.Context, r *run, key string, size int64) error {
	if err := r.target.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	if err := e.h.Queries().DeleteStorageMoveKey(ctx, store.DeleteStorageMoveKeyParams{MoveID: r.move, ObjectKey: key}); err != nil {
		return err
	}
	r.doneObjects.Add(-1)
	r.doneBytes.Add(-size)
	r.mu.Lock()
	r.verifyBad[key]++
	n := r.verifyBad[key]
	r.mu.Unlock()
	if ProblemVerdict(ProblemFacts{Side: SideTarget, Kind: ProblemMismatch, Attempts: n}) == VerdictFail {
		r.setFail(key, "target_mismatch")
	}
	if e.hooks.afterDropKey != nil {
		e.hooks.afterDropKey(key)
	}
	return nil
}

// noRows tells a query that found nothing.
func noRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }
