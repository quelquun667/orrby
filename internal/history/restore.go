package history

// The restore (work B3): RestoreVersion makes an old version the content of
// a file again, in one write transaction (BEGIN IMMEDIATE, the DSN's
// _txlock); Restore puts a file, a folder or a space root back as it was at
// a date, in short write transactions of at most 500 changes (see Restore).
// The triggers of 00027 record them like any other change: restoring to the
// restore's At minus one second undoes it.
//
// Rights are those of the reading (access.go): nobody brings back an item
// they could not reach today by browsing, nor changes one they could not
// change. An item the viewer may not see is neither changed, counted nor
// listed; its name only makes a restored item "name (2)", as any other
// taken name does.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/files"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/preview"
	"github.com/quelquun667/orrby/internal/quota"
	"github.com/quelquun667/orrby/internal/storage"
)

// restoreTxDone, when set (tests), gets how long each restore's write
// transaction held the lock.
var restoreTxDone func(time.Duration)

// writeTx runs fn in a write transaction: the whole change, or nothing.
func (r *Reader) writeTx(ctx context.Context, fn func(q *store.Queries) error) error {
	start := time.Now()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("history: begin: %w", err)
	}
	// A restore goes on when its caller leaves (context.WithoutCancel),
	// but not once the session that asked for it ended: asked under the
	// write lock, like inflight.Gate.RunTx (#352).
	if err := inflight.Cause(ctx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err := fn(r.q.WithTx(tx)); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("history: commit: %w", err)
	}
	if restoreTxDone != nil {
		restoreTxDone(time.Since(start))
	}
	return nil
}

// dropBlobs deletes the objects a committed restore queued (its dropped
// thumbnails).
func (r *Reader) dropBlobs(ctx context.Context, keys []string) {
	if len(keys) > 0 && r.deleteBlobs != nil {
		r.deleteBlobs(context.WithoutCancel(ctx), keys)
	}
}

// mayWrite reports whether chain gives the viewer "write" (a read-only
// space caps it at read).
func mayWrite(sc spaceCtx, chain access.Chain) bool {
	return len(chain) > 0 && access.Allows(sc.judge.Level(chain), access.Modify)
}

// changeInstant is the date of a restore's change and the last history line
// before it: now, or the last line of the space when the clock is behind it.
func (r *Reader) changeInstant(ctx context.Context, q *store.Queries, spaceID int64) (at, afterID int64, err error) {
	last, err := q.HistoryLastAt(ctx, spaceID)
	if err != nil {
		return 0, 0, fmt.Errorf("history: last line of space %d: %w", spaceID, err)
	}
	if afterID, err = q.HistoryMaxLineID(ctx); err != nil {
		return 0, 0, fmt.Errorf("history: last line: %w", err)
	}
	return max(r.now().Unix(), last), afterID, nil
}

// checkQuota refuses delta more bytes in sp (ErrQuotaExceeded) when they
// do not fit in the quota they count in: the owner's in a personal space,
// the viewer's in a shared one (as an upload). The old versions count in
// no quota; the trash does.
func checkQuota(ctx context.Context, q *store.Queries, sp store.Space, viewer int64, delta int64) error {
	if delta <= 0 {
		return nil
	}
	_ = viewer // a team space counts in its own quota, never the viewer's (#274)
	st, err := quota.Load(ctx, q, quota.SubjectFor(sp))
	if err != nil {
		return fmt.Errorf("history: %w", err)
	}
	if !st.Allows(st.Used, 0, delta) {
		return addon.ErrQuotaExceeded
	}
	return nil
}

// keptFor reports whether key is an old content of node id, kept for the
// history (history_blobs has one owner per key: never another node's).
func keptFor(ctx context.Context, q *store.Queries, key sql.NullString, id string) (bool, error) {
	if !key.Valid {
		return false, nil
	}
	b, err := q.HistoryBlobByKey(ctx, key.String)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("history: old content %s: %w", key.String, err)
	}
	return b.NodeID == id, nil
}

// setContent makes l's content the content of the live file n again, in the
// caller's transaction, as "Replace" does (internal/api replaceContent): the
// key, size, type and digest in one UPDATE, the thumbnails dropped (their
// objects queued; the keys returned to delete after the commit), the
// preview queued again when the content needs one, the current content kept
// as an old version, and an "update" event naming the key (the author of
// the version).
func setContent(ctx context.Context, q *store.Queries, n store.Node, l store.NodeHistory, at int64, userID int64) ([]string, error) {
	thumbs, err := q.ListThumbnails(ctx, n.ID)
	if err != nil {
		return nil, fmt.Errorf("history: thumbnails of %s: %w", n.ID, err)
	}
	dropped := make([]string, 0, len(thumbs))
	for _, t := range thumbs {
		dropped = append(dropped, t.ObjectKey)
	}
	if err := q.DeleteThumbnails(ctx, n.ID); err != nil {
		return nil, fmt.Errorf("history: drop the thumbnails of %s: %w", n.ID, err)
	}
	if err := q.DropPreviewJob(ctx, n.ID); err != nil {
		return nil, fmt.Errorf("history: drop the preview job of %s: %w", n.ID, err)
	}
	if _, err := q.ReplaceNodeContent(ctx, store.ReplaceNodeContentParams{
		ObjectKey: l.ObjectKey, Size: l.Size, Mime: l.Mime, Sha256: l.Sha256,
		UpdatedAt: max(at, n.UpdatedAt), ThumbState: preview.InitialState(l.Mime), ID: n.ID,
	}); err != nil {
		return nil, fmt.Errorf("history: restore the content of %s: %w", n.ID, err)
	}
	if err := q.HistoryTakeBlob(ctx, l.ObjectKey.String); err != nil {
		return nil, fmt.Errorf("history: take back %s: %w", l.ObjectKey.String, err)
	}
	if n.ObjectKey.Valid {
		if err := q.HistoryReleaseBlob(ctx, store.HistoryReleaseBlobParams{
			ObjectKey: n.ObjectKey.String, NodeID: n.ID, SpaceID: n.SpaceID, Size: n.Size, ReleasedAt: at,
		}); err != nil {
			return nil, fmt.Errorf("history: keep %s: %w", n.ObjectKey.String, err)
		}
	}
	if l.Sha256.Valid {
		// nodes_sha256_change clears a digest left as it was: the same
		// content under another key has the same digest.
		if err := q.SetReplacedSHA256(ctx, store.SetReplacedSHA256Params{Sha256: l.Sha256, ID: n.ID}); err != nil {
			return nil, fmt.Errorf("history: digest of %s: %w", n.ID, err)
		}
	}
	return dropped, event(ctx, q, n.ID, n.SpaceID, "update", l.ObjectKey, l.Size, false, at, userID)
}

// event records one change in node_events (who did it: the versions' authors).
func event(ctx context.Context, q *store.Queries, id string, spaceID int64, typ string, key sql.NullString, size int64, dir bool, at, userID int64) error {
	err := q.InsertNodeEvent(ctx, store.InsertNodeEventParams{
		NodeID: id, SpaceID: spaceID, Type: typ, ObjectKey: key,
		Size: sql.NullInt64{Int64: size, Valid: !dir}, At: at,
		UserID: sql.NullInt64{Int64: userID, Valid: userID != 0},
	})
	if err != nil {
		return fmt.Errorf("history: record %s of %s: %w", typ, id, err)
	}
	return nil
}

// viewOf is a live node as the viewer gets it back; parent is its folder's
// chain today.
func viewOf(ctx context.Context, q *store.Queries, p access.Person, sc spaceCtx, n store.Node, parent access.Chain) (addon.NodeView, error) {
	v := addon.NodeView{Node: nodeOf(n), Created: unix(n.CreatedAt), Thumbnail: preview.StateNone}
	if !n.IsDir {
		switch n.ThumbState {
		case preview.StatePending, preview.StateReady, preview.StateFailed:
			v.Thumbnail = n.ThumbState
		}
	} else {
		kids, err := q.ListChildren(ctx, store.ListChildrenParams{SpaceID: n.SpaceID, ParentID: nullID(n.ID)})
		if err != nil {
			return v, fmt.Errorf("history: children of %s: %w", n.ID, err)
		}
		chain := append(access.Chain{sc.acl.node(n)}, parent...)
		for _, k := range kids {
			if ReachableNow(sc.judge, chain, sc.acl.node(k)) {
				v.ChildCount++
			}
		}
	}
	fav, err := q.FavoritesAmong(ctx, store.FavoritesAmongParams{UserID: p.UserID, Ids: []string{n.ID}})
	if err != nil {
		return v, fmt.Errorf("history: favorites: %w", err)
	}
	v.Favorite = len(fav) > 0
	return v, nil
}

// RestoreVersion makes an old version the file's content again
// (addon.History.RestoreVersion).
func (r *Reader) RestoreVersion(ctx context.Context, viewer addon.UserID, nodeID, versionID string) (addon.VersionRestoreResult, error) {
	if !validNodeID(nodeID) {
		return addon.VersionRestoreResult{}, addon.ErrInvalidRequest
	}
	lineID, openErr := r.OpenVersion(nodeID, versionID)
	// The object is looked for before the write transaction (S3 answers
	// slowly; a restored backup may name an object that is gone); what it
	// found is told only after the rights.
	var statErr error
	if openErr == nil {
		l, err := r.q.HistoryLine(ctx, store.HistoryLineParams{ID: lineID, NodeID: nodeID})
		if err == nil && l.ObjectKey.Valid {
			_, statErr = r.storage.Stat(ctx, l.ObjectKey.String)
		}
	}
	var out addon.VersionRestoreResult
	var dropped []string
	err := r.writeTx(ctx, func(q *store.Queries) error {
		p, err := person(ctx, q, viewer)
		if err != nil {
			return err
		}
		nn, err := resolveNode(ctx, q, p, nodeID)
		if err != nil {
			return err
		}
		if nn.node.IsDir || !access.Allows(nn.level, access.View) || openErr != nil {
			return addon.ErrNotFound
		}
		if _, err := historySpace(ctx, q, nn.sc.sp); err != nil {
			return err
		}
		l, err := q.HistoryLine(ctx, store.HistoryLineParams{ID: lineID, NodeID: nodeID})
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (l.IsDir || !l.ObjectKey.Valid || l.Kind == "gone")) {
			return addon.ErrNotFound // compacted away since, or not a content
		}
		if err != nil {
			return fmt.Errorf("history: line %d: %w", lineID, err)
		}
		if !mayWrite(nn.sc, nn.chain) || !mayWrite(nn.sc, nn.chain[1:]) {
			return addon.ErrForbidden
		}
		if nn.node.DeletedAt.Valid {
			return addon.ErrInTrash
		}
		parent := nn.chain[1:]
		if l.ObjectKey == nn.node.ObjectKey {
			out.Node, err = viewOf(ctx, q, p, nn.sc, nn.node, parent)
			return err
		}
		// Read again here: the purge deletes an object right after the
		// commit that forgets it.
		kept, err := keptFor(ctx, q, l.ObjectKey, nodeID)
		if err != nil {
			return err
		}
		if !kept || errors.Is(statErr, storage.ErrNotFound) {
			return addon.ErrVersionGone
		}
		if statErr != nil {
			return fmt.Errorf("history: stat %s: %w", l.ObjectKey.String, statErr)
		}
		if err := checkQuota(ctx, q, nn.sc.sp, p.UserID, l.Size-nn.node.Size); err != nil {
			return err
		}
		at, after, err := r.changeInstant(ctx, q, nn.sc.sp.ID)
		if err != nil {
			return err
		}
		if dropped, err = setContent(ctx, q, nn.node, storeLine(l), at, p.UserID); err != nil {
			return err
		}
		if err := q.HistoryStampLines(ctx, store.HistoryStampLinesParams{At: at, AfterID: after}); err != nil {
			return fmt.Errorf("history: date the restore: %w", err)
		}
		n, err := q.GetNode(ctx, nodeID)
		if err != nil {
			return fmt.Errorf("history: read %s again: %w", nodeID, err)
		}
		out.At = unix(at)
		out.Node, err = viewOf(ctx, q, p, nn.sc, n, parent)
		return err
	})
	if err != nil {
		return addon.VersionRestoreResult{}, err
	}
	r.dropBlobs(ctx, dropped)
	return out, nil
}

// storeLine is a HistoryLine row as a node_history line.
func storeLine(l store.HistoryLineRow) store.NodeHistory {
	return store.NodeHistory{ID: l.ID, NodeID: l.NodeID, SpaceID: l.SpaceID, At: l.At, Kind: l.Kind, ParentID: l.ParentID,
		PrevParentID: l.PrevParentID, Name: l.Name, IsDir: l.IsDir, Size: l.Size, Mime: l.Mime, ObjectKey: l.ObjectKey,
		Sha256: l.Sha256, CreatedAt: l.CreatedAt, ModifiedAt: l.ModifiedAt, Trashed: l.Trashed, Narrowed: l.Narrowed}
}

// ---- Restore of a file, a folder or a space root at a date ----

// heading is where a change of a restore is counted.
type heading int

const (
	headRestored heading = iota + 1
	headChanged
	headMoved
	headBroughtBack
)

// restoreOp is one item a restore puts back as it was (line).
type restoreOp struct {
	id   string
	line store.NodeHistory
	now  *store.Node // nil: created again with its old id
	// parent and name are where it goes; place: its folder, name or trash
	// changes; content: its content of then becomes its content.
	parent, name   string
	place, content bool
	head           heading
	// narrowed: created again with the inheritance cut and hidden (it was
	// narrowed; its entries are gone). delta: the bytes it adds to the
	// quota, as planned.
	narrowed bool
	delta    int64
}

// itemState is what a restore does to an item of the tree of then, for the
// items under it.
type itemState int

const (
	stateThere   itemState = iota // put back, or already as it was: its items may go in it
	stateSkipped                  // seen, left out (no_access): its items are left out too
	stateDropped                  // not told: nothing under it is told either
)

// restorePlan is a restore computed in the caller's transaction.
type restorePlan struct {
	sc     spaceCtx
	target string // "" for the space root
	ops    []*restoreOp
	byID   map[string]*restoreOp
	trash  []string
	// trashFrom is the folder each item to trash is in.
	trashFrom map[string]string
	plan      addon.RestorePlan
	delta     int64 // bytes added to the quota
	// changes is the number of items the restore changes.
	changes int
	// undo is what "Undo" restores to the restore's instant minus one
	// second ("" the space root): the target, or the folder holding it and
	// every folder an item was brought back from. undoOK is false when the
	// viewer may not restore any folder that would undo it: no "Undo".
	undo   string
	undoOK bool
}

// restoreChunk is the most changes one write transaction of a restore
// makes, and restorePause how long the lock is given back between two
// (design decision, 2026-11-19). A change costs about 0.65 ms (the triggers
// of nodes), so a chunk holds the lock about a third of a second; by then
// SQLite's busy handler retries a waiting writer every 100 ms, so a pause
// of 100 ms lets it in. A restore in one transaction held the lock 10 s for
// 10,000 changes, and every other writer failed after its busy_timeout of
// 5 s.
const (
	restoreChunk = 500
	restorePause = 100 * time.Millisecond
)

// restoreChunkDone, when set (tests), is called after each chunk committed
// with how many chunks are done, before the pause; restoreStarting once the
// plan is checked, before the first chunk.
var (
	restoreChunkDone func(n int)
	restoreStarting  func()
	// restoreBeforeHold, when set (tests), runs once a restore's plan is
	// read, before it takes the hold of its space.
	restoreBeforeHold func()
)

// Restore puts a file, a folder or a space root back as it was at a date
// (addon.History.Restore).
//
// The plan is computed in a read transaction (no lock), checked against
// Expect, the cap and the quota; then it is applied in chunks of at most
// r.chunk changes, each in its own write transaction that reads its items
// again and applies them to the state of the moment, as a restore run again
// would. What a chunk cannot apply (an item gone, its folder gone, moved out)
// and what a stop leaves is Remaining: running the same restore again puts
// it back, and leaves alone what is already as it was.
func (r *Reader) Restore(ctx context.Context, viewer addon.UserID, req addon.RestoreRequest) (addon.RestoreResult, error) {
	switch {
	case req.At.IsZero(), (req.NodeID == "") == (req.SpaceID == 0), req.SpaceID < 0,
		req.NodeID != "" && !validNodeID(req.NodeID), !req.DryRun && req.Expect == "":
		return addon.RestoreResult{}, addon.ErrInvalidRequest
	}
	t := r.clampAt(req.At)
	// One restore of a space at a time. The space is held only once the
	// plan is checked (404, 403, before_floor and the other errors of the
	// plan come first), so that a caller who may not reach a space never
	// holds it: holding it before let anyone make the restores of a space
	// they cannot see answer restore_busy. The hold is a try, never a wait;
	// a dry run never holds. A plan read before the hold may miss what
	// another restore of the space changed until it let go: when one ended
	// in between, the plan is read again under the hold, and checked again.
	var out addon.RestoreResult
	var pl *restorePlan
	var p access.Person
	held := int64(0) // the space this restore holds
	defer func() {
		if held != 0 {
			r.releaseSpace(held)
		}
	}()
	for pass := 0; ; pass++ {
		ended := r.restoresEnded()
		err := r.readTx(ctx, func(q *store.Queries) error {
			var err error
			if p, err = person(ctx, q, viewer); err != nil {
				return err
			}
			if pl, err = planRestore(ctx, q, p, req.NodeID, req.SpaceID, t); err != nil {
				return err
			}
			out.Plan = pl.plan
			if !req.DryRun && held == 0 {
				if restoreBeforeHold != nil {
					restoreBeforeHold()
				}
				if !r.holdSpace(pl.sc.sp.ID) {
					return addon.ErrRestoreBusy
				}
				held = pl.sc.sp.ID
			}
			if !req.DryRun && pl.sc.sp.ID != held {
				return addon.ErrPlanChanged // moved to another space meanwhile
			}
			if !req.DryRun && req.Expect != pl.plan.Fingerprint {
				return addon.ErrPlanChanged
			}
			if pl.changes > addon.MaxRestoreChanges {
				return addon.ErrRestoreTooLarge
			}
			return checkQuota(ctx, q, pl.sc.sp, p.UserID, pl.delta)
		})
		if err != nil {
			return addon.RestoreResult{}, err
		}
		if req.DryRun || pass > 0 || r.restoresEnded() == ended {
			break
		}
	}
	if req.DryRun {
		return out, nil
	}
	// Once started, a restore goes to its end even when the caller leaves:
	// the person confirmed it. Orrby stopping cuts it between two changes
	// (the chunk running is rolled back); running it again finishes it.
	ctx = context.WithoutCancel(ctx)
	ap := &applier{r: r, pl: pl, viewer: viewer, userID: p.UserID, applied: map[string]bool{},
		batch: sql.NullString{String: uuid.NewString(), Valid: true}}
	steps := pl.steps()
	if restoreStarting != nil {
		restoreStarting()
	}
	for start := 0; start < len(steps); start += r.chunk {
		end := min(start+r.chunk, len(steps))
		part := steps[start:end]
		if err := ap.chunk(ctx, part); err != nil {
			if ap.done == 0 && ap.at == 0 {
				return addon.RestoreResult{}, err
			}
			// Some chunks are in: tell what is left rather than fail.
			r.logger.Warn("history: restore stopped", "space", pl.sc.sp.ID, "target", pl.target,
				"done", ap.done, "left", len(steps)-start, "error", err)
			ap.left += len(steps) - start
			break
		}
		if restoreChunkDone != nil {
			restoreChunkDone(start/r.chunk + 1)
		}
		if end < len(steps) && r.pause > 0 {
			r.sleep(r.pause)
		}
	}
	r.dropBlobs(ctx, ap.dropped)
	out.Done, out.Remaining = ap.done, ap.left
	if ap.at != 0 {
		out.At = unix(ap.at)
		if pl.undoOK {
			out.UndoNodeID, out.UndoSpaceID = pl.undo, pl.sc.sp.ID
		}
	}
	if pl.target != "" {
		err := r.readTx(ctx, func(q *store.Queries) error {
			n, err := q.GetNode(ctx, pl.target)
			if errors.Is(err, sql.ErrNoRows) {
				return nil // deleted for good meanwhile
			}
			if err != nil {
				return fmt.Errorf("history: read %s again: %w", pl.target, err)
			}
			if n.SpaceID != pl.sc.sp.ID {
				return nil
			}
			// The rights of now: the target may have been moved, or its
			// rights changed, during the restore.
			if p, err = person(ctx, q, viewer); err != nil {
				return err
			}
			sc, err := spaceFor(ctx, q, p, pl.sc.sp.ID)
			if err != nil {
				return err
			}
			lf := newLiveFolders(sc)
			if err := lf.load(ctx, q, []string{n.ParentID.String}); err != nil {
				return err
			}
			parent, ok := lf.chain(n.ParentID.String)
			if !ok || !ReachableNow(sc.judge, parent, sc.acl.node(n)) {
				return nil
			}
			v, err := viewOf(ctx, q, p, sc, n, parent)
			out.Node = &v
			return err
		})
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

// holdSpace marks space id as being restored; false when another restore
// holds it.
func (r *Reader) holdSpace(id int64) bool {
	r.busyMu.Lock()
	defer r.busyMu.Unlock()
	if r.busy[id] {
		return false
	}
	r.busy[id] = true
	return true
}

func (r *Reader) releaseSpace(id int64) {
	r.busyMu.Lock()
	defer r.busyMu.Unlock()
	delete(r.busy, id)
	r.ended++
}

// restoresEnded is how many restores let their space go so far.
func (r *Reader) restoresEnded() uint64 {
	r.busyMu.Lock()
	defer r.busyMu.Unlock()
	return r.ended
}

// planRestore computes what restoring nodeID (or the root of spaceID) to t
// changes, for p. The errors come in the contract's order.
func planRestore(ctx context.Context, q *store.Queries, p access.Person, nodeID string, spaceID int64, t int64) (*restorePlan, error) {
	var sc spaceCtx
	var target nodeNow
	if nodeID != "" {
		var err error
		if target, err = resolveNode(ctx, q, p, nodeID); err != nil {
			return nil, err
		}
		sc = target.sc
	} else {
		var err error
		if sc, err = spaceFor(ctx, q, p, spaceID); err != nil {
			return nil, err
		}
		if !sc.judge.FolderListable(Chain(nil, sc.acl.root)) {
			return nil, addon.ErrNotFound
		}
	}
	hs, err := historySpace(ctx, q, sc.sp)
	if err != nil {
		return nil, err
	}
	if t < hs.FloorAt {
		return nil, &addon.BeforeFloorError{Floor: unix(hs.FloorAt)}
	}
	b := &planner{ctx: ctx, q: q, sc: sc, pl: &restorePlan{sc: sc, target: nodeID},
		td: newToday(), lf: newLiveFolders(sc), state: map[string]itemState{}, chainT: map[string]access.Chain{},
		final: map[string]access.Chain{}, scope: map[string]store.Node{}, walked: map[string]bool{}}
	if err := b.thenTree(t); err != nil {
		return nil, err
	}
	if nodeID != "" {
		err = b.target(target, t)
	} else {
		err = b.root()
	}
	if err != nil {
		return nil, err
	}
	if err := b.walk(); err != nil {
		return nil, err
	}
	if err := b.added(); err != nil {
		return nil, err
	}
	// Before the names: a file left out keeps its name, which no other
	// item may then take.
	if err := b.fileTypes(); err != nil {
		return nil, err
	}
	if err := b.names(); err != nil {
		return nil, err
	}
	b.finish(t)
	return b.pl, nil
}

// planner builds a restorePlan.
type planner struct {
	ctx context.Context
	q   *store.Queries
	sc  spaceCtx
	pl  *restorePlan
	td  *today
	lf  *liveFolders
	// then: the items of the space at t, out of the trash; kids by folder
	// then ("" the root), in line order.
	then map[string]store.NodeHistory
	kids map[string][]string
	// top is the target ("" the root); topParent the folder it goes back
	// in, ancestors its folders today (a folder that is one is not moved
	// into it).
	top       string
	topParent string
	ancestors map[string]bool
	state     map[string]itemState
	// chainT is a folder's chain then (today's entries); final its chain
	// once restored.
	chainT, final map[string]access.Chain
	// scope holds the nodes today under the target, and under what the
	// restore brings back: what is not of then there goes to the trash.
	scope  map[string]store.Node
	walked map[string]bool // items of then seen by the viewer
	// path is the target and its folders today, from the space root down;
	// sources the folders today of the items brought back.
	path      []string
	pathNodes []store.Node
	sources   []string
}

func (b *planner) thenTree(t int64) error {
	lines, err := b.q.HistorySpaceAt(b.ctx, store.HistorySpaceAtParams{SpaceID: b.sc.sp.ID, At: t})
	if err != nil {
		return fmt.Errorf("history: space %d at %d: %w", b.sc.sp.ID, t, err)
	}
	b.then = make(map[string]store.NodeHistory, len(lines))
	b.kids = map[string][]string{}
	for _, l := range lines {
		if l.Trashed {
			continue
		}
		b.then[l.NodeID] = l
		b.kids[l.ParentID.String] = append(b.kids[l.ParentID.String], l.NodeID)
	}
	return nil
}

// addScope adds the nodes of today under id (id included) to the scope.
func (b *planner) addScope(id string) error {
	rows, err := b.q.SubtreeNodes(b.ctx, id)
	if err != nil {
		return fmt.Errorf("history: subtree of %s: %w", id, err)
	}
	return b.addRows(rows)
}

// addRows adds SubtreeNodes rows to the scope.
func (b *planner) addRows(rows []store.SubtreeNodesRow) error {
	var parents []string
	for _, row := range rows {
		b.scope[row.Node.ID] = row.Node
		if row.Node.IsDir {
			parents = append(parents, row.Node.ID)
		}
		parents = append(parents, row.Node.ParentID.String)
	}
	return b.lf.load(b.ctx, b.q, parents)
}

// nowChain is the chain today of a live node (trash ignored: a node in the
// trash is judged where it was) and of its folder; ok false when a folder
// above it is gone.
func (b *planner) nowChain(n store.Node) (own, parent access.Chain, ok bool) {
	parent, ok = b.lf.chain(n.ParentID.String)
	if !ok {
		return nil, nil, false
	}
	return append(access.Chain{b.sc.acl.node(n)}, parent...), parent, true
}

// target sets the plan of the target node: it must have been there at t as
// the viewer may see it (ErrNotThen), and the viewer must be able to change
// it and the folder it goes back in (ErrForbidden).
func (b *planner) target(nn nodeNow, t int64) error {
	id := nn.node.ID
	b.top = id
	l, ok := b.then[id]
	if !ok {
		return addon.ErrNotThen
	}
	ft, err := folderAt(b.ctx, b.q, newTimelines(b.q), b.sc, l.ParentID.String, t, b.td)
	if err != nil {
		return err
	}
	if err := b.td.load(b.ctx, b.q, []string{id}); err != nil {
		return err
	}
	step := b.td.step(b.sc, id, l.Narrowed)
	if !ft.there || !SeesAt(b.sc.judge, ft.chain, step) {
		return addon.ErrNotThen
	}
	if err := b.addScope(id); err != nil {
		return err
	}
	path, err := b.q.NodeAncestors(b.ctx, id)
	if err != nil {
		return fmt.Errorf("history: ancestors of %s: %w", id, err)
	}
	b.ancestors = map[string]bool{}
	for _, n := range path {
		b.ancestors[n.ID] = true
		b.path = append(b.path, n.ID)
	}
	b.pathNodes = path
	// Its folder then when it is still there and the viewer reaches it;
	// otherwise the space root (the trash's rule).
	dest, destChain := "", Chain(nil, b.sc.acl.root)
	if dp := l.ParentID.String; dp != "" {
		if err := b.lf.load(b.ctx, b.q, []string{dp}); err != nil {
			return err
		}
		if n, ok := b.lf.nodes[dp]; ok && !n.DeletedAt.Valid {
			if c, ok := b.lf.chain(dp); ok && ReachableNow(b.sc.judge, c[1:], c[0]) {
				dest, destChain = dp, c
			}
		}
	}
	if !mayWrite(b.sc, nn.chain) || !mayWrite(b.sc, nn.chain[1:]) || !mayWrite(b.sc, destChain) {
		return addon.ErrForbidden
	}
	b.topParent = dest
	b.walked[id] = true
	b.chainT[id] = append(access.Chain{step.chainNode()}, ft.chain...)
	b.final[id] = append(access.Chain{b.sc.acl.node(nn.node)}, destChain...)
	n := nn.node
	op := &restoreOp{id: id, line: l, now: &n, parent: dest, name: l.Name}
	b.state[id] = stateThere
	return b.change(op, true)
}

// root sets the plan of a space root: the viewer must be able to change it.
func (b *planner) root() error {
	root := Chain(nil, b.sc.acl.root)
	if !mayWrite(b.sc, root) {
		return addon.ErrForbidden
	}
	nodes, err := b.q.HistorySpaceNodes(b.ctx, b.sc.sp.ID)
	if err != nil {
		return fmt.Errorf("history: nodes of space %d: %w", b.sc.sp.ID, err)
	}
	for _, n := range nodes {
		b.scope[n.ID] = n
		b.lf.nodes[n.ID] = n
	}
	b.chainT[""], b.final[""] = root, root
	b.state[""] = stateThere
	return nil
}

// change decides what op does to a live item the viewer reaches: nothing
// when it is as it was, otherwise a change counted under its heading.
// inScope tells an item under the target today from one brought back.
func (b *planner) change(op *restoreOp, inScope bool) error {
	n, l := *op.now, op.line
	op.place = n.DeletedAt.Valid || n.ParentID.String != op.parent || n.Name != op.name
	op.content = !l.IsDir && n.ObjectKey != l.ObjectKey
	if op.content {
		kept, err := keptFor(b.ctx, b.q, l.ObjectKey, op.id)
		if err != nil {
			return err
		}
		if !kept {
			// Its content of then is gone: put back in place with the
			// content it has, or left as it is.
			op.content = false
			if !op.place {
				b.skip(op.id, l.Name, addon.SkipContentGone)
				return nil
			}
		}
	}
	switch {
	case !op.place && !op.content:
		return nil
	case n.DeletedAt.Valid:
		op.head = headRestored
	case !inScope:
		op.head = headBroughtBack
		b.sources = append(b.sources, n.ParentID.String)
	case op.place:
		op.head = headMoved
	default:
		op.head = headChanged
	}
	if op.content {
		op.delta = l.Size - n.Size
		b.pl.delta += op.delta
	}
	b.pl.ops = append(b.pl.ops, op)
	return nil
}

func (b *planner) skip(id, name string, why addon.SkipReason) {
	b.pl.plan.Skipped = append(b.pl.plan.Skipped, addon.SkippedItem{ID: id, Name: name, Reason: why})
}

// walk goes down the tree of then from the target, parents first.
func (b *planner) walk() error {
	if b.top != "" && !b.then[b.top].IsDir {
		return nil // a file
	}
	queue := []string{b.top}
	for len(queue) > 0 {
		level := queue
		queue = nil
		var ids []string
		for _, f := range level {
			ids = append(ids, b.kids[f]...)
		}
		if err := b.td.load(b.ctx, b.q, ids); err != nil {
			return err
		}
		var parents []string
		for _, id := range ids {
			if n, ok := b.td.nodes[id]; ok {
				parents = append(parents, n.ParentID.String)
			}
		}
		if err := b.lf.load(b.ctx, b.q, parents); err != nil {
			return err
		}
		for _, f := range level {
			for _, id := range b.kids[f] {
				seen, err := b.item(f, id)
				if err != nil {
					return err
				}
				if seen && b.then[id].IsDir {
					queue = append(queue, id)
				}
			}
		}
	}
	return nil
}

// item plans one item of then, in folder f then. It reports whether the
// viewer saw it then (its items are looked at only then).
func (b *planner) item(f, id string) (bool, error) {
	l := b.then[id]
	step := b.td.step(b.sc, id, l.Narrowed)
	if !SeesAt(b.sc.judge, b.chainT[f], step) {
		return false, nil
	}
	b.walked[id] = true
	n, exists := b.td.nodes[id]
	if exists && n.SpaceID != b.sc.sp.ID {
		b.state[id] = stateDropped // moved to another space: not told
		return true, nil
	}
	// Deleted for good, it comes back as the reading shows it (Step): a
	// narrowed one with the inheritance cut and hidden, without entries.
	own := step.chainNode()
	if exists {
		own = b.sc.acl.node(n)
	}
	if l.IsDir {
		b.chainT[id] = append(access.Chain{step.chainNode()}, b.chainT[f]...)
		b.final[id] = append(access.Chain{own}, b.final[f]...)
	}
	parentState := b.state[f]
	if parentState == stateDropped {
		b.state[id] = stateDropped
		return true, nil
	}
	if !exists {
		// Deleted for good: a folder is created again with its old id, a
		// file only when its content of then is kept.
		switch {
		case parentState != stateThere || !mayWrite(b.sc, b.final[f]):
			b.state[id] = stateSkipped
			b.skip(id, l.Name, addon.SkipNoAccess)
			return true, nil
		case step.Narrowed && !reachesClosed(b.sc, b.final[f], own):
			// Its entries went with it: it would come back closed to the
			// viewer, who may not bring back what they could not reach.
			b.state[id] = stateSkipped
			b.skip(id, l.Name, addon.SkipRightsGone)
			return true, nil
		case !l.IsDir:
			kept, err := keptFor(b.ctx, b.q, l.ObjectKey, id)
			if err != nil {
				return true, err
			}
			if !kept {
				b.state[id] = stateSkipped
				b.skip(id, l.Name, addon.SkipContentGone)
				return true, nil
			}
		}
		b.state[id] = stateThere
		b.pl.ops = append(b.pl.ops, &restoreOp{id: id, line: l, parent: f, name: l.Name, place: true, head: headRestored,
			narrowed: step.Narrowed, delta: l.Size})
		b.pl.delta += l.Size
		return true, nil
	}
	own2, parentNow, ok := b.nowChain(n)
	if !ok || !ReachableNow(b.sc.judge, parentNow, own2[0]) {
		// Out of the viewer's reach today: left where it is, not told.
		b.state[id] = stateDropped
		return true, nil
	}
	if b.ancestors[id] {
		// A folder the target is in now: it cannot go under the target.
		b.state[id] = stateDropped
		b.skip(id, l.Name, addon.SkipHoldsTarget)
		return true, nil
	}
	_, inScope := b.scope[id]
	op := &restoreOp{id: id, line: l, now: &n, parent: f, name: l.Name}
	mayChange := mayWrite(b.sc, own2) && mayWrite(b.sc, parentNow)
	destOK := parentState == stateThere && mayWrite(b.sc, b.final[f])
	place := n.DeletedAt.Valid || n.ParentID.String != f || n.Name != l.Name
	content := !l.IsDir && n.ObjectKey != l.ObjectKey
	if !place && !content {
		b.state[id] = stateThere
		return true, nil
	}
	if !mayChange || !destOK {
		if !inScope {
			return true, addon.ErrForbidden // brought back from elsewhere: all or nothing
		}
		b.state[id] = stateSkipped
		b.skip(id, l.Name, addon.SkipNoAccess)
		return true, nil
	}
	if !inScope && n.IsDir {
		rows, err := b.q.SubtreeNodes(b.ctx, id)
		if err != nil {
			return true, fmt.Errorf("history: subtree of %s: %w", id, err)
		}
		// The explorer's depth limit, with what it holds today.
		if len(b.final[id])-1+folderHeight(rows)-1 > files.MaxFolderDepth {
			b.state[id] = stateDropped
			b.skip(id, l.Name, addon.SkipTooDeep)
			return true, nil
		}
		if err := b.addRows(rows); err != nil {
			return true, err
		}
	}
	b.state[id] = stateThere
	return true, b.change(op, inScope)
}

// added puts in the trash, in one batch, what is under the target today
// but was not then (created since, or moved in), when the viewer sees it
// and may change it and everything under it; what they see and may not
// change is skipped (no_access), what they do not see is not touched.
func (b *planner) added() error {
	moving := map[string]bool{}
	for _, op := range b.pl.ops {
		if op.now != nil && op.place {
			moving[op.id] = true
		}
	}
	children := map[string][]string{}
	for id, n := range b.scope {
		children[n.ParentID.String] = append(children[n.ParentID.String], id)
	}
	// Candidates: live, not of then, seen and changeable.
	cand := map[string]bool{}
	for id, n := range b.scope {
		if b.walked[id] || n.DeletedAt.Valid || id == b.top {
			continue
		}
		own, parent, ok := b.nowChain(n)
		if !ok || !ReachableNow(b.sc.judge, parent, own[0]) {
			continue
		}
		if mayWrite(b.sc, own) && mayWrite(b.sc, parent) {
			cand[id] = true
		} else {
			b.skip(id, n.Name, addon.SkipNoAccess)
		}
	}
	// A folder goes only with everything under it: an item that stays in
	// it (not seen, not changeable, or of then and left as it is) keeps it.
	var ok func(id string) bool
	memo := map[string]bool{}
	ok = func(id string) bool {
		if v, seen := memo[id]; seen {
			return v
		}
		memo[id] = false
		res := true
		for _, c := range children[id] {
			if b.scope[c].DeletedAt.Valid || moving[c] {
				continue
			}
			if !cand[c] || !ok(c) {
				res = false
			}
		}
		memo[id] = res
		return res
	}
	b.pl.trashFrom = map[string]string{}
	for id := range cand {
		if ok(id) {
			b.pl.trash = append(b.pl.trash, id)
			b.pl.trashFrom[id] = b.scope[id].ParentID.String
		} else {
			b.skip(id, b.scope[id].Name, addon.SkipNoAccess)
		}
	}
	slices.Sort(b.pl.trash)
	return nil
}

// names gives each item put back its name of then, or "name (2)" when an
// item that stays there (seen or not) has it.
func (b *planner) names() error {
	trashed := map[string]bool{}
	for _, id := range b.pl.trash {
		trashed[id] = true
	}
	leaving := map[string]bool{}
	into := map[string][]*restoreOp{}
	for _, op := range b.pl.ops {
		if op.place {
			leaving[op.id] = true
			into[op.parent] = append(into[op.parent], op)
		}
	}
	kidsNow := map[string][]store.Node{}
	for _, n := range b.scope {
		if !n.DeletedAt.Valid {
			kidsNow[n.ParentID.String] = append(kidsNow[n.ParentID.String], n)
		}
	}
	for parent, ops := range into {
		used := map[string]bool{}
		var stay []store.Node
		if _, in := b.scope[parent]; in || (parent == "" && b.top == "") {
			stay = kidsNow[parent]
		} else {
			kids, err := b.q.ListChildren(b.ctx, store.ListChildrenParams{SpaceID: b.sc.sp.ID, ParentID: nullID(parent)})
			if err != nil {
				return fmt.Errorf("history: children of %q: %w", parent, err)
			}
			stay = kids
		}
		for _, n := range stay {
			if !leaving[n.ID] && !trashed[n.ID] {
				used[n.Name] = true
			}
		}
		slices.SortFunc(ops, func(a, c *restoreOp) int { return strings.Compare(a.id, c.id) })
		for _, op := range ops {
			if used[op.name] {
				op.name = files.UniqueName(op.name, op.line.IsDir, func(s string) bool { return used[s] })
			}
			used[op.name] = true
			if op.now != nil && op.head == headMoved && !op.content && op.now.ParentID.String == op.parent &&
				op.now.Name == op.name && !op.now.DeletedAt.Valid {
				op.place = false // its own name taken back: nothing to do
			}
		}
	}
	return nil
}

// fileTypes leaves out (SkipFileType) each file the restore would make
// appear under a name a file type rule of the space refuses now, as an
// upload, a copy or a rename would be refused there (#329).
func (b *planner) fileTypes() error {
	rules, err := quota.LoadRules(b.ctx, b.q)
	if err != nil || len(rules) == 0 {
		return err
	}
	place, err := quota.PlaceOf(b.ctx, b.q, b.sc.sp)
	if err != nil {
		return err
	}
	allowed := func(name string) bool {
		ok, _ := quota.FileTypeAllowed(rules, name, quota.MimeFromName(name), place)
		return ok
	}
	for _, op := range b.pl.ops {
		if restoreTypeRefused(op, allowed) {
			op.place, op.content = false, false
			b.pl.delta -= op.delta
			b.skip(op.id, op.line.Name, addon.SkipFileType)
		}
	}
	return nil
}

// restoreTypeRefused reports whether op would make a file appear under a
// name allowed refuses: created again, out of the trash, or renamed from a
// name allowed accepts. A file already there under a refused name (kept
// from before the rule) may still be moved or get an old content back:
// no refused type appears. Pure.
func restoreTypeRefused(op *restoreOp, allowed func(name string) bool) bool {
	if op.line.IsDir || !op.place || allowed(op.name) {
		return false
	}
	return op.now == nil || op.now.DeletedAt.Valid || allowed(op.now.Name)
}

// finish counts the plan and seals its fingerprint.
func (b *planner) finish(t int64) {
	pl := b.pl
	ops := pl.ops[:0]
	for _, op := range pl.ops {
		if op.place || op.content {
			ops = append(ops, op)
		}
	}
	pl.ops = ops
	pl.byID = make(map[string]*restoreOp, len(ops))
	h := sha256.New()
	put := func(format string, a ...any) { _, _ = fmt.Fprintf(h, format, a...) }
	put("restore v1\x00%d\x00%s\x00%d\x00", b.sc.sp.ID, b.top, t)
	sorted := slices.Clone(ops)
	slices.SortFunc(sorted, func(a, c *restoreOp) int { return strings.Compare(a.id, c.id) })
	for _, op := range sorted {
		pl.byID[op.id] = op
		switch op.head {
		case headRestored:
			pl.plan.Restored++
		case headChanged:
			pl.plan.Changed++
		case headMoved:
			pl.plan.Moved++
		case headBroughtBack:
			pl.plan.BroughtBack++
		}
		put("op\x00%s\x00%d\x00%s\x00%s\x00%v\x00%v\x00%s\x00", op.id, op.head, op.parent, op.name,
			op.place, op.content, op.line.ObjectKey.String)
		// And the item as it is now: a change made to it since the dry run
		// is a changed plan, even when the restore would undo it.
		if n := op.now; n != nil {
			put("now\x00%s\x00%s\x00%s\x00%v\x00", n.ParentID.String, n.Name, n.ObjectKey.String, n.DeletedAt.Valid)
		}
	}
	pl.plan.Trashed = len(pl.trash)
	for _, id := range pl.trash {
		put("trash\x00%s\x00", id)
	}
	slices.SortFunc(pl.plan.Skipped, func(a, c addon.SkippedItem) int { return strings.Compare(a.ID, c.ID) })
	if pl.plan.Skipped == nil {
		pl.plan.Skipped = []addon.SkippedItem{}
	}
	for _, s := range pl.plan.Skipped {
		put("skip\x00%s\x00%s\x00%s\x00", s.ID, s.Name, s.Reason)
	}
	put("delta\x00%d", pl.delta)
	pl.plan.Fingerprint = base64.RawURLEncoding.EncodeToString(h.Sum(nil))
	pl.changes = len(ops) + len(pl.trash)
	pl.undo, pl.undoOK = b.undoTarget()
}

// undoTarget is the deepest of the target and its folders today that also
// holds every folder an item is brought back from ("" the space root), and
// that the viewer may restore (write on it and on its folder): restoring it
// to the restore's instant minus one second sends them back. ok is false
// when the viewer may restore none of them.
func (b *planner) undoTarget() (id string, ok bool) {
	deepest := len(b.path) - 1
	for _, src := range b.sources {
		up := map[string]bool{}
		for id := src; id != ""; {
			up[id] = true
			n, ok := b.lf.nodes[id]
			if !ok {
				break
			}
			id = n.ParentID.String
		}
		for deepest >= 0 && !up[b.path[deepest]] {
			deepest--
		}
	}
	for i := deepest; i >= 0; i-- {
		if c := b.sc.acl.chain(b.pathNodes[:i+1]); mayWrite(b.sc, c) && mayWrite(b.sc, c[1:]) {
			return b.path[i], true
		}
	}
	return "", mayWrite(b.sc, Chain(nil, b.sc.acl.root))
}

// folderHeight is how many folders deep a subtree goes: 0 for a file, 1 for
// a folder holding no folder (as the explorer counts it).
func folderHeight(rows []store.SubtreeNodesRow) int {
	height := 0
	for _, row := range rows {
		if row.Node.IsDir {
			height = max(height, int(row.Depth)+1)
		}
	}
	return height
}

// ---- Applying a plan, chunk by chunk ----

// step is one change of a restore: an item to the trash (trash, with the
// folder it was in when planned), or an item put back (op).
type step struct {
	trash, from string
	op          *restoreOp
}

// steps lists the changes of pl in the order they apply: the trash first
// (it frees the names the items put back take), then the items put back
// that add no bytes, parents first, then the files that add bytes (nothing
// goes in a file, so none is needed first). Every byte the restore gives
// back is given back before one is taken: a chunk is judged on the quota as
// it is, never on a credit from later changes that may not be made (an item
// moved or out of reach by then).
func (pl *restorePlan) steps() []step {
	out := make([]step, 0, pl.changes)
	for _, id := range pl.trash {
		out = append(out, step{trash: id, from: pl.trashFrom[id]})
	}
	grows := func(op *restoreOp) bool { return !op.line.IsDir && op.delta > 0 }
	for _, op := range pl.ops {
		if !grows(op) {
			out = append(out, step{op: op})
		}
	}
	for _, op := range pl.ops {
		if grows(op) {
			out = append(out, step{op: op})
		}
	}
	return out
}

// applier applies a plan chunk by chunk.
type applier struct {
	r      *Reader
	pl     *restorePlan
	viewer addon.UserID
	userID int64
	// batch and at: every item the restore trashes goes in one trash batch,
	// dated at the instant of the first chunk that changes something (the
	// trash restores it at once), whatever chunk trashes it. at stays 0
	// while nothing changed: no instant, no "Undo".
	batch   sql.NullString
	at      int64
	applied map[string]bool // ops applied, or found as they should be
	// done and left count the changes made and those not made.
	done, left int
	dropped    []string
}

// outcome is what a chunk did with one change.
type outcome int

const (
	outDone    outcome = iota // made
	outAlready                // already as the plan wants it: nothing to do
	outLeft                   // could not be made: Remaining
)

// chunkCtx is what a chunk judges its items with: the viewer and the
// space's entries as they are when the chunk starts.
type chunkCtx struct {
	q  *store.Queries
	sc spaceCtx
}

// path reads id and its folders today, from the root down ("" the root:
// none); ok false when one of them is not of this space.
func (c chunkCtx) path(ctx context.Context, id string) ([]store.Node, bool, error) {
	if id == "" {
		return nil, true, nil
	}
	path, err := c.q.NodeAncestors(ctx, id)
	if err != nil {
		return nil, false, fmt.Errorf("history: ancestors of %s: %w", id, err)
	}
	for _, n := range path {
		if n.SpaceID != c.sc.sp.ID {
			return nil, false, nil
		}
	}
	return path, len(path) > 0, nil
}

// changeable reports whether the viewer reaches id today and may change it
// where it is (write on it and on its folder), with the rights of now.
func (c chunkCtx) changeable(ctx context.Context, id string) (bool, error) {
	path, ok, err := c.path(ctx, id)
	if err != nil || !ok {
		return false, err
	}
	own := c.sc.acl.chain(path)
	return ReachableNow(c.sc.judge, own[1:], own[0]) && mayWrite(c.sc, own) && mayWrite(c.sc, own[1:]), nil
}

// chunk applies part in one write transaction: every item is read again and
// judged as it is now, with the rights of now. Nothing of the chunk stays
// when it fails.
func (a *applier) chunk(ctx context.Context, part []step) error {
	var done, left int
	var dropped []string
	applied := map[string]bool{}
	first := a.at
	err := a.r.writeTx(ctx, func(q *store.Queries) error {
		sp := a.pl.sc.sp.ID
		p, err := person(ctx, q, a.viewer)
		if err != nil {
			return err
		}
		sc, err := spaceFor(ctx, q, p, sp)
		if err != nil {
			return err
		}
		cc := chunkCtx{q: q, sc: sc}
		at, after, err := a.r.changeInstant(ctx, q, sp)
		if err != nil {
			return err
		}
		if first == 0 {
			first = at
		}
		var trash []string
		for _, s := range part {
			if s.op != nil {
				continue
			}
			o, err := trashable(ctx, cc, s)
			if err != nil {
				return err
			}
			switch o {
			case outDone:
				trash = append(trash, s.trash)
			case outLeft:
				left++
			}
		}
		for ids := range slices.Chunk(trash, chunk) {
			if _, err := q.SetDeletedAt(ctx, store.SetDeletedAtParams{DeletedAt: sql.NullInt64{Int64: first, Valid: true},
				TrashBatch: a.batch, Ids: ids}); err != nil {
				return fmt.Errorf("history: trash %d items: %w", len(ids), err)
			}
		}
		for _, id := range trash {
			if err := event(ctx, q, id, sp, "delete", sql.NullString{}, 0, true, at, a.userID); err != nil {
				return err
			}
		}
		done += len(trash)
		var delta int64
		folders := map[string]bool{} // live folders of this chunk
		pending := func(id string) bool {
			op := a.pl.byID[id]
			return op != nil && op.place && !a.applied[id] && !applied[id]
		}
		for _, s := range part {
			if s.op == nil {
				continue
			}
			o, keys, d, err := a.apply(ctx, cc, s.op, at, pending, folders)
			if err != nil {
				return err
			}
			dropped = append(dropped, keys...)
			delta += d
			switch o {
			case outDone:
				done++
				applied[s.op.id] = true
			case outAlready:
				applied[s.op.id] = true
			case outLeft:
				left++
			}
		}
		if delta > 0 {
			if err := overQuota(ctx, q, a.pl.sc.sp, a.userID); err != nil {
				return err
			}
		}
		if err := q.HistoryStampLines(ctx, store.HistoryStampLinesParams{At: at, AfterID: after}); err != nil {
			return fmt.Errorf("history: date the restore: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if done > 0 {
		a.at = first // the restore's instant: that of its first change
	}
	a.done += done
	a.left += left
	a.dropped = append(a.dropped, dropped...)
	for id := range applied {
		a.applied[id] = true
	}
	return nil
}

// overQuota refuses a chunk that took the quota it counts in past its
// limit (checkQuota, after the change). What the rest of the plan would
// give back is not counted: it comes first (steps), and a change skipped
// would leave the quota past its limit.
func overQuota(ctx context.Context, q *store.Queries, sp store.Space, viewer int64) error {
	_ = viewer // a team space counts in its own quota, never the viewer's (#274)
	st, err := quota.Load(ctx, q, quota.SubjectFor(sp))
	if err != nil {
		return fmt.Errorf("history: %w", err)
	}
	if st.Limit != nil && st.Mode == quota.Block && st.Used > *st.Limit {
		return addon.ErrQuotaExceeded
	}
	return nil
}

// trashable judges an item the plan trashes, as it is now: outDone to trash
// it (live, still in the folder it was in, and the viewer may still change
// it there), outAlready when it is in the trash already, outLeft when it is
// gone, was moved since, or is out of the viewer's rights now.
func trashable(ctx context.Context, cc chunkCtx, s step) (outcome, error) {
	n, err := cc.q.GetNode(ctx, s.trash)
	if errors.Is(err, sql.ErrNoRows) {
		return outLeft, nil
	}
	if err != nil {
		return 0, fmt.Errorf("history: read %s: %w", s.trash, err)
	}
	switch {
	case n.SpaceID != cc.sc.sp.ID || n.ParentID.String != s.from:
		return outLeft, nil
	case n.DeletedAt.Valid:
		return outAlready, nil
	}
	if ok, err := cc.changeable(ctx, s.trash); err != nil || !ok {
		return outLeft, err
	}
	return outDone, nil
}

// folderLive reports whether id is a live folder of space sp ("" the root).
func folderLive(ctx context.Context, q *store.Queries, sp int64, id string) (bool, error) {
	if id == "" {
		return true, nil
	}
	n, err := q.GetNode(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("history: read %s: %w", id, err)
	}
	return n.SpaceID == sp && n.IsDir && !n.DeletedAt.Valid, nil
}

// freeName is the name an item put back takes in parent: want when nobody
// else holds it; when an item this restore moves later holds it, that item
// gets a temporary name until its turn (two items that swapped their
// names); otherwise "want (2)", as the plan would give with the tree of
// the moment.
func freeName(ctx context.Context, q *store.Queries, sp int64, parent, want, self string, dir bool, pending func(string) bool) (string, error) {
	holder := func(name string) (string, error) {
		var n store.Node
		var err error
		if parent == "" {
			n, err = q.HistoryLiveRootByName(ctx, store.HistoryLiveRootByNameParams{SpaceID: sp, Name: name})
		} else {
			n, err = q.HistoryLiveChildByName(ctx, store.HistoryLiveChildByNameParams{SpaceID: sp, ParentID: nullID(parent), Name: name})
		}
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("history: who holds %q: %w", name, err)
		}
		return n.ID, nil
	}
	h, err := holder(want)
	if err != nil || h == "" || h == self {
		return want, err
	}
	if pending(h) {
		if err := q.HistoryRenameNode(ctx, store.HistoryRenameNodeParams{Name: ".orrby-restore-" + h, ID: h}); err != nil {
			return "", fmt.Errorf("history: rename %s for a while: %w", h, err)
		}
		return want, nil
	}
	var qerr error
	name := files.UniqueName(want, dir, func(s string) bool {
		h, err := holder(s)
		qerr = errors.Join(qerr, err)
		return h != "" && h != self
	})
	return name, qerr
}

// apply puts one item back as the plan says, judged as it is now with the
// rights of now: created again, out of the trash, moved, renamed, its
// content of then. It returns the thumbnails dropped and the bytes added to
// the quota. An item moved since the plan (it may be in a folder the viewer
// does not see now), out of the viewer's rights, that would go under itself
// or past the depth limit, or whose content of then is gone, is left as it
// is (outLeft).
func (a *applier) apply(ctx context.Context, cc chunkCtx, op *restoreOp, at int64, pending func(string) bool,
	folders map[string]bool) (outcome, []string, int64, error) {
	q := cc.q
	sp, l := a.pl.sc.sp.ID, op.line
	cur, err := q.GetNode(ctx, op.id)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, nil, 0, fmt.Errorf("history: read %s: %w", op.id, err)
	}
	switch {
	case exists && cur.SpaceID != sp, !exists && op.now != nil:
		return outLeft, nil, 0, nil // moved to another space, or deleted for good since
	case exists && (op.now == nil || cur.ParentID != op.now.ParentID):
		// Moved since the plan (out of a folder the viewer may not see
		// now, perhaps), or created again meanwhile: left where it is.
		return outLeft, nil, 0, nil
	}
	live, seen := folders[op.parent]
	if !seen {
		if live, err = folderLive(ctx, q, sp, op.parent); err != nil {
			return 0, nil, 0, err
		}
		// Once live, a folder stays live for the rest of the chunk: its
		// trash comes first, and nothing put back takes one away. One not
		// live yet is read again (the chunk may create it).
		if live {
			folders[op.parent] = true
		}
	}
	if !live {
		return outLeft, nil, 0, nil
	}
	if exists {
		if ok, err := cc.changeable(ctx, op.id); err != nil || !ok {
			return outLeft, nil, 0, err
		}
	}
	if !exists || (op.place && cur.ParentID.String != op.parent) {
		if ok, err := a.mayGoIn(ctx, cc, op, exists); err != nil || !ok {
			return outLeft, nil, 0, err
		}
	}
	if !exists {
		// Created again with its old id: a file only while its content of
		// then is kept (read again here: the purge deletes right after the
		// commit that forgets it).
		if !l.IsDir {
			kept, err := keptFor(ctx, q, l.ObjectKey, op.id)
			if err != nil || !kept {
				return outLeft, nil, 0, err
			}
		}
		name, err := freeName(ctx, q, sp, op.parent, l.Name, op.id, l.IsDir, pending)
		if err != nil {
			return 0, nil, 0, err
		}
		if err := createAgain(ctx, q, op, name, sp); err != nil {
			return 0, nil, 0, err
		}
		return outDone, nil, l.Size, event(ctx, q, op.id, sp, "create", l.ObjectKey, l.Size, l.IsDir, at, a.userID)
	}
	made := false
	if op.place && (cur.DeletedAt.Valid || cur.ParentID.String != op.parent || (cur.Name != l.Name && cur.Name != op.name)) {
		name, err := freeName(ctx, q, sp, op.parent, l.Name, op.id, l.IsDir, pending)
		if err != nil {
			return 0, nil, 0, err
		}
		// One statement: out of the trash (what was trashed with it stays
		// there unless the plan puts it back too), folder and name.
		if _, err := q.RestoreNode(ctx, store.RestoreNodeParams{ParentID: nullID(op.parent), Name: name, ID: op.id}); err != nil {
			return 0, nil, 0, fmt.Errorf("history: put %s back: %w", op.id, err)
		}
		typ := "move"
		if cur.DeletedAt.Valid {
			typ = "restore"
		}
		if err := event(ctx, q, op.id, sp, typ, l.ObjectKey, l.Size, l.IsDir, at, a.userID); err != nil {
			return 0, nil, 0, err
		}
		made = true
	}
	var dropped []string
	var delta int64
	if op.content && cur.ObjectKey != l.ObjectKey {
		kept, err := keptFor(ctx, q, l.ObjectKey, op.id)
		if err != nil {
			return 0, nil, 0, err
		}
		if !kept {
			// Forgotten by the purge since the plan: the content of then
			// cannot come back, so the change is not made.
			return outLeft, nil, 0, nil
		}
		n := cur
		if made { // moved: read again
			if n, err = q.GetNode(ctx, op.id); err != nil {
				return 0, nil, 0, fmt.Errorf("history: read %s: %w", op.id, err)
			}
		}
		if dropped, err = setContent(ctx, q, n, l, at, a.userID); err != nil {
			return 0, nil, 0, err
		}
		delta, made = l.Size-n.Size, true
	}
	if !made {
		return outAlready, nil, 0, nil
	}
	return outDone, dropped, delta, nil
}

// mayGoIn reports whether op may go into its folder now: the viewer may
// write there and reaches it by browsing (someone may have moved it into a
// folder hidden from them since the plan); a folder does not go under itself (someone may have moved
// the destination into it since the plan: a cycle) nor past the explorer's
// depth limit with what it holds now; an item created again narrowed must
// stay in the viewer's reach.
func (a *applier) mayGoIn(ctx context.Context, cc chunkCtx, op *restoreOp, exists bool) (bool, error) {
	path, ok, err := cc.path(ctx, op.parent)
	if err != nil || !ok {
		return false, err
	}
	dest := cc.sc.acl.chain(path)
	if !mayWrite(cc.sc, dest) || !cc.sc.judge.FolderListable(dest) {
		return false, nil
	}
	if op.line.IsDir {
		for _, n := range path {
			if n.ID == op.id {
				return false, nil
			}
		}
		height := 1
		if exists {
			rows, err := cc.q.SubtreeNodes(ctx, op.id)
			if err != nil {
				return false, fmt.Errorf("history: subtree of %s: %w", op.id, err)
			}
			height = folderHeight(rows)
		}
		if len(path)+height > files.MaxFolderDepth {
			return false, nil
		}
	}
	if !exists && op.narrowed {
		return reachesClosed(cc.sc, dest, narrowedNode()), nil
	}
	return true, nil
}

// reachesClosed reports whether the viewer would reach, and may change, an
// item created again narrowed (own) in the folder whose chain is parent.
func reachesClosed(sc spaceCtx, parent access.Chain, own access.Node) bool {
	return ReachableNow(sc.judge, parent, own) && mayWrite(sc, append(access.Chain{own}, parent...))
}

// narrowedNode is an item created again that was narrowed: the inheritance
// cut and hidden, without entries (they went with it). Step.chainNode reads
// a narrowed item deleted for good the same way.
func narrowedNode() access.Node {
	return access.Node{InheritACL: false, HiddenWithoutAccess: true}
}

// createAgain creates an item deleted for good again, with its old id and
// dates, in its folder under name; narrowed, with the inheritance cut and
// hidden (narrowedNode).
func createAgain(ctx context.Context, q *store.Queries, op *restoreOp, name string, spaceID int64) error {
	l := op.line
	thumb := preview.StateNone
	if !l.IsDir {
		thumb = preview.InitialState(l.Mime)
	}
	own := access.Node{InheritACL: true}
	if op.narrowed {
		own = narrowedNode()
	}
	err := q.HistoryCreateNodeWithDates(ctx, store.HistoryCreateNodeWithDatesParams{
		ID: op.id, SpaceID: spaceID, ParentID: nullID(op.parent), Name: name, IsDir: l.IsDir,
		Size: l.Size, Mime: l.Mime, ObjectKey: l.ObjectKey, Sha256: l.Sha256,
		CreatedAt: l.CreatedAt, UpdatedAt: l.ModifiedAt, ThumbState: thumb,
		InheritAcl: own.InheritACL, HiddenWithoutAccess: own.HiddenWithoutAccess,
	})
	if err != nil {
		return fmt.Errorf("history: create %s again: %w", op.id, err)
	}
	if l.ObjectKey.Valid {
		if err := q.HistoryTakeBlob(ctx, l.ObjectKey.String); err != nil {
			return fmt.Errorf("history: take back %s: %w", l.ObjectKey.String, err)
		}
	}
	return nil
}
