package api

// Making a copy (files_copy.go plans it). The bytes are written first, each
// object under an upload intent named "copy:<id>" and kept in
// s.uploads.storing (the hourly sweepIntents leaves it alone), while the
// copy's size is reserved in s.uploads.copies (quota and disk, as the
// uploads in progress). Then the nodes are made:
//
//   - a copy of at most copyChunk nodes in one transaction: it shows whole,
//     or not at all;
//   - a larger one chunk by chunk, copyChunk nodes per transaction with a
//     pause between two (yieldWriters), as a purge does: one transaction of
//     20,000 nodes held the writes of the whole server for 14 s, past the
//     busy timeout of 5 s (coordinator's decision, 2026-12-11). Its
//     top-level items show from the first chunk under a free name and fill
//     up chunk by chunk. A copy whose folder is trashed or deleted meanwhile
//     stops at its next chunk (errCopyGone); a copy moved meanwhile goes on
//     where it is (its nodes go under its folders by id).
//
// "Replace" happens in the last transaction only: the item there goes to
// the trash and the copy takes its name. A copy cancelled or failed before
// leaves it in place.
//
// A copy cancelled or failed keeps what it committed, as a copy cut on a
// desktop does (coordinator's decision, 2026-12-11): the top-level items a
// chunked task committed stay, under the free name they showed under
// ("name (2)" when the name is taken, a "replace" included), with all that
// was put in them meanwhile, and the task's result says how many files of
// how many are there and under which names (Kept, written by Cleanup). Only
// what was never committed goes, by Cleanup: the objects with their
// intents, the stages in a mounted space. A run after a stop of Orrby that
// finds such a copy makes no second one beside it: the task fails, the copy
// kept; Retry makes a whole one.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/files"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/quota"
	"github.com/quelquun667/orrby/internal/space"
	"github.com/quelquun667/orrby/internal/storage"
)

// copyChunk is how many nodes one transaction of a copy makes. Measured on
// the CT (TestCopyCommitCostBreakdown, load 8 on 4 cores): 0.29 ms per node
// with the prepared statements below, so 2,000 nodes hold the writes about
// 0.6 s. Tests lower it.
var copyChunk = 2000

// copyBeforeCommit, when set (tests), runs before each transaction of a
// copy with the count of nodes committed before it.
var copyBeforeCommit func(ctx context.Context, done int)

// The insert statements of a copy's commit, prepared once per transaction:
// the generated queries are parsed again on every call, and CreateNode
// returns the whole row (2.46 ms per node with them, 0.29 ms prepared, both
// at load 8; 0.71 ms with them at load 1.8).
const (
	copyInsertNodeSQL = `INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key, sha256, created_at, updated_at, thumb_state)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	copyInsertEventSQL = `INSERT INTO node_events (node_id, space_id, type, object_key, size, at, user_id)
VALUES (?, ?, 'create', ?, ?, ?, ?)`
	copyDeleteIntentSQL = `DELETE FROM upload_intents WHERE object_key = ?`
)

// copyStage is a folder being copied into a mounted space: the hidden
// folder .orrby-copy-<id> of the target folder is the copied folder itself
// (rel "" in Mkdir), renamed to its name by Commit without replacing
// anything (space.ErrExists: Commit again with "name (2)"). One per copied
// folder; a file copied alone goes through the space's Write.
type copyStage = space.Stage

// copyStager is what a copy needs of a mounted space: CopyStage, and Write
// for a file copied alone.
type copyStager interface {
	CopyStage(ctx context.Context, dir string, id string) (copyStage, error)
	Write(ctx context.Context, dir space.Ref, name string, r io.Reader, o space.WriteOptions) (space.Ref, space.Entry, error)
}

var _ copyStager = (*space.MountedSpace)(nil)

// copyStagerFor returns the stage maker of the mounted space spaceID; tests
// replace it.
var copyStagerFor = func(s *Server, spaceID int64) (copyStager, error) {
	ms, err := s.openMount(spaceID)
	if err != nil {
		return nil, errSpaceOffline
	}
	st, ok := ms.(copyStager)
	if !ok {
		return nil, errNotImplemented
	}
	return st, nil
}

// copyStageID names the stage of the i-th top-level item of copy id (a
// folder; Cleanup aborts one for every index of the params).
func copyStageID(id string, i int) string { return id + "-" + strconv.Itoa(i) }

// copyTaskID is the id of the copy a task makes: its Cleanup finds what a
// run cut by a stop wrote.
func copyTaskID(taskID int64) string { return "t" + strconv.FormatInt(taskID, 10) }

// copyIntent names the upload intents of copy id.
func copyIntent(id string) string { return "copy:" + id }

// copyReport is a copy task's result (CopyReport in web/src/lib/api/types.ts).
type copyReport struct {
	Copied  int            `json:"copied"`
	Bytes   int64          `json:"bytes"`
	Items   []copyItemJSON `json:"items"`
	Skipped []copySkipJSON `json:"skipped"`
	More    int            `json:"more"`
	// SpaceID is the target's space: a copy to a space root has no output
	// node, and "Show" leads there (C7 of REV98-C).
	SpaceID int64 `json:"spaceId,omitempty"`
	// Planned is how many files the copy was to make: one cut keeps Copied
	// of them.
	Planned int `json:"planned"`
	// Kept names the top-level items a copy cancelled or failed left in
	// place, as they are named when Cleanup ran.
	Kept []string `json:"kept,omitempty"`
	// Count, Target and Source say what is copied where, for the title in
	// Activity, from the queue on (copyHeadOf): how many top-level items,
	// the target folder's name (empty at a space root: SpaceID names it),
	// and the name of the only item. A copy whose caller may not list the
	// target (Blind) names no item: the target and the count only.
	Count  int    `json:"count,omitempty"`
	Target string `json:"target,omitempty"`
	Source string `json:"source,omitempty"`
	// Partial, internal, holds the top-level items committed by the chunks
	// of a copy not finished.
	Partial []string `json:"partial,omitempty"`
	// Placed, internal, holds the top-level items a copy into a mounted
	// space put in place (renamed or written) before a stop cut it: the
	// run after the stop leaves them as they are and copies the others.
	Placed []copyPlaced `json:"placed,omitempty"`
	// Blind, internal: the caller may not list the target (copyPlan.blind):
	// Items, Kept and the names in Placed stay empty.
	Blind bool `json:"blind,omitempty"`
	// Done, internal, says the copy is whole: written by the last
	// transaction itself, so that a run cut right after it (a stop of
	// Orrby before the task ends) copies nothing again.
	Done bool `json:"done,omitempty"`
}

// copyPlaced is a top-level item a copy into a mounted space put in place
// (ID: its source), under Name, with what it added to the report.
type copyPlaced struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Copied  int            `json:"copied"`
	Bytes   int64          `json:"bytes"`
	Skipped []copySkipJSON `json:"skipped,omitempty"`
	More    int            `json:"more,omitempty"`
}

// since is what the report gained since it was the report was.
func (r *copyReport) since(was copyReport) copyPlaced {
	return copyPlaced{Copied: r.Copied - was.Copied, Bytes: r.Bytes - was.Bytes,
		Skipped: slices.Clone(r.Skipped[len(was.Skipped):]), More: r.More - was.More}
}

// add counts again what an item put in place by an earlier run added.
func (r *copyReport) add(p copyPlaced) {
	r.Copied += p.Copied
	r.Bytes += p.Bytes
	for _, s := range p.Skipped {
		r.skip(s.Name, s.Reason)
	}
	r.More += p.More
}

type copyItemJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type copySkipJSON struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// copyMaxSkipped is how many skipped files a report names.
const copyMaxSkipped = 100

func (r *copyReport) skip(name, reason string) {
	if len(r.Skipped) < copyMaxSkipped {
		r.Skipped = append(r.Skipped, copySkipJSON{Name: name, Reason: reason})
		return
	}
	r.More++
}

// copied is one object written for a file of the copy.
type copied struct {
	key, sha, mime string
	size           int64
}

// copyRun is one copy being made.
type copyRun struct {
	s        *Server
	user     store.User
	plan     copyPlan
	id       string
	taskID   int64
	progress func(float64)
	// keys are the objects written whose intents are not committed.
	keys []string
	// newID maps a copied node to its copy, once committed.
	newID map[string]string
	// made holds the copy of each top-level item (zero ID until made).
	made       []store.Node
	childCount map[string]int64
	rep        copyReport
	// placed holds the top-level items in place in a mounted space: by an
	// earlier run of the task (read back by Run), then by this one.
	placed    []copyPlaced
	doneBytes int64
	doneFiles int64
}

func (s *Server) newCopyRun(user store.User, plan copyPlan, id string, taskID int64, progress func(float64)) *copyRun {
	return &copyRun{s: s, user: user, plan: plan, id: id, taskID: taskID, progress: progress,
		newID: map[string]string{}, made: make([]store.Node, len(plan.tops)), childCount: map[string]int64{},
		rep: copyHeadOf(plan)}
}

// copyHeadOf is the report of plan before anything is copied: what every
// report of its task starts from (the title's words, the space, the files
// planned).
func copyHeadOf(plan copyPlan) copyReport {
	rep := copyReport{Items: []copyItemJSON{}, Skipped: []copySkipJSON{}, Planned: plan.files, Blind: plan.blind(),
		SpaceID: plan.target.Space.ID, Count: len(plan.tops)}
	if plan.target.Folder != nil {
		rep.Target = plan.target.Folder.Name
	}
	if len(plan.tops) == 1 && !rep.Blind {
		rep.Source = plan.tops[0].src.Node.Name
	}
	return rep
}

// head is the part of r's report every result of its task keeps.
func (r *copyRun) head() copyReport {
	rep := copyReport{Items: []copyItemJSON{}, Skipped: []copySkipJSON{}}
	rep.Planned, rep.SpaceID, rep.Blind = r.rep.Planned, r.rep.SpaceID, r.rep.Blind
	rep.Count, rep.Target, rep.Source = r.rep.Count, r.rep.Target, r.rep.Source
	return rep
}

// do makes the copy: reserved, written, committed. On failure what it
// wrote and did not commit goes; ctx's error is returned when it ended.
func (r *copyRun) do(ctx context.Context) error {
	release, err := r.s.reserveCopy(ctx, r.id, r.user, r.plan)
	if err != nil {
		return err
	}
	defer release()
	if isMounted(r.plan.target.Space) {
		err = r.toMounted(ctx)
	} else {
		err = r.toManaged(ctx)
	}
	if err != nil {
		r.forget(context.WithoutCancel(ctx))
		if errors.Is(err, storage.ErrUnavailable) {
			// The storage that failed the copy also failed the deletes of
			// its objects: the queue is tried again soon, not in an hour.
			r.s.retryBlobDeletesLater()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	for _, n := range r.made {
		if n.ID != "" && !r.rep.Blind {
			r.rep.Items = append(r.rep.Items, copyItemJSON{ID: n.ID, Name: n.Name})
		}
	}
	r.s.wakePreviews()
	r.s.wakeHashes()
	r.s.storageMemo.forget(r.user.ID)
	return nil
}

// copyForgetWait is how long a task's run waits for the deletes of the
// objects it drops: its cancel shows once Run and Cleanup returned, and a
// slow storage must not hold it (the deletes go on behind; the queue keeps
// what fails).
const copyForgetWait = 200 * time.Millisecond

// forget deletes the objects written and not committed, with their intents:
// all queued in one transaction, then deleted with one wait at most (one
// per object before, each a transaction and a delete: the cancel of a chunk
// of 2,000 nodes showed after 30 to 72 s, and a storage down held a run
// 1 s per object, ESS98).
func (r *copyRun) forget(ctx context.Context) {
	if len(r.keys) == 0 {
		return
	}
	// A cleanup: it runs even when the request's session ended (#352).
	ctx = inflight.Cleanup(ctx)
	dctx, cancel := context.WithTimeout(ctx, uploadFinishTimeout)
	defer cancel()
	keys := r.keys
	r.keys = nil
	err := r.s.withTx(dctx, func(q *store.Queries) error {
		for _, k := range keys {
			if err := intentToPendingDelete(dctx, q, k, r.s.now()); err != nil {
				return err
			}
		}
		return nil
	})
	for _, k := range keys {
		r.s.endStoring(k)
	}
	if err != nil {
		// The intents stay: the hourly sweep (sweepIntents) queues them.
		r.s.logger.ErrorContext(ctx, "copy: queue the delete of unused objects", "count", len(keys), "error", err.Error())
		return
	}
	wait := blobDeleteWait
	if r.taskID != 0 {
		wait = copyForgetWait
	}
	r.s.deleteQueuedBlobsWithin(dctx, keys, wait)
}

// topsJSON is the copies of the top-level items, in the order asked.
func (r *copyRun) topsJSON() []nodeJSON {
	out := make([]nodeJSON, 0, len(r.made))
	for _, n := range r.made {
		if n.ID != "" && !r.rep.Blind {
			out = append(out, toNodeJSON(n, r.childCount[n.ID]))
		}
	}
	return out
}

func (r *copyRun) tick(size int64) {
	r.doneBytes += size
	r.doneFiles++
	if r.progress != nil {
		r.progress(copyProgress(r.doneBytes, r.doneFiles, r.plan.bytes, int64(r.plan.files)))
	}
}

// copyItem is one node of the copy and the top-level item it is under.
type copyItem struct {
	top int
	n   store.Node
}

// toManaged copies into a managed space, chunk by chunk.
func (r *copyRun) toManaged(ctx context.Context) error {
	var items []copyItem
	for i, t := range r.plan.tops {
		for _, n := range t.nodes {
			items = append(items, copyItem{top: i, n: n})
		}
	}
	chunk := max(copyChunk, 1)
	single := len(items) <= chunk
	for start := 0; start < len(items); start += chunk {
		part := items[start:min(start+chunk, len(items))]
		last := start+len(part) == len(items)
		objs := map[string]copied{}
		for _, it := range part {
			if it.n.IsDir {
				continue
			}
			// A cancel or a stop acts between two files, not at the end of
			// the chunk (30 to 72 s for 2,000 nodes, ESS98): the chunk is
			// dropped, its objects go by forget.
			if err := ctx.Err(); err != nil {
				return err
			}
			c, ok, err := r.copyFile(ctx, it.top, it.n)
			if err != nil {
				return err
			}
			if ok {
				objs[it.n.ID] = c
			}
		}
		if copyBeforeCommit != nil {
			copyBeforeCommit(ctx, start)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		var res copyCommit
		err := r.s.withSQLTx(ctx, func(tx *sql.Tx, q *store.Queries) error {
			var err error
			res, err = r.commit(ctx, tx, q, part, objs, last, single)
			return err
		})
		if err != nil {
			return err
		}
		for src, id := range res.newID {
			r.newID[src] = id
		}
		for i, n := range res.made {
			r.made[i] = n
		}
		for id, c := range res.children {
			r.childCount[id] += c
		}
		var bytes int64
		for _, c := range objs {
			bytes += c.size
			r.rep.Copied++
		}
		r.rep.Bytes += bytes
		for _, k := range r.keys {
			r.s.endStoring(k)
		}
		r.keys = nil
		r.s.copyCommitted(r.id, bytes)
		if !last {
			yieldWriters(ctx)
		}
	}
	return nil
}

// copyCommit is what one transaction made.
type copyCommit struct {
	newID    map[string]string
	made     map[int]store.Node
	children map[string]int64
}

// commit makes the nodes of part in the transaction tx: the caller may still
// add to the target, the quota takes the bytes written, the folders made
// by an earlier chunk are still live, each object's intent is still there
// (errIntentGone otherwise), and on the last chunk "replace" happens.
func (r *copyRun) commit(ctx context.Context, tx *sql.Tx, q *store.Queries, part []copyItem, objs map[string]copied,
	last, single bool,
) (copyCommit, error) {
	res := copyCommit{newID: map[string]string{}, made: map[int]store.Node{}, children: map[string]int64{}}
	now := r.s.now()
	u, err := q.GetUserByID(ctx, r.user.ID)
	if err := copyOwnerAllowed(u, err); err != nil {
		return res, err
	}
	u = RequestPerson(ctx, u)
	targetID := ""
	if r.plan.target.Folder != nil {
		targetID = r.plan.target.Folder.ID
	}
	fa, err := accessFolder(ctx, q, u, r.plan.target.Space.ID, targetID)
	if errors.Is(err, errNodeNotFound) {
		return res, errParentInvalid
	}
	if err != nil {
		return res, err
	}
	if ae := uploadAllowed(fa); ae != nil {
		return res, ae
	}
	var bytes int64
	for _, c := range objs {
		bytes += c.size
	}
	if err := copyQuotaAtCommit(ctx, q, fa.Space, bytes); err != nil {
		return res, err
	}
	checked := map[string]bool{}
	for _, it := range part {
		pid := r.newID[it.n.ParentID.String]
		if pid == "" || checked[pid] || it.n.ID == r.plan.tops[it.top].src.Node.ID {
			continue
		}
		n, err := q.GetNode(ctx, pid)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && n.DeletedAt.Valid) {
			return res, errCopyGone
		}
		if err != nil {
			return res, fmt.Errorf("read the copy's folder %s: %w", pid, err)
		}
		checked[pid] = true
	}
	stmts := make([]*sql.Stmt, 3)
	for i, text := range []string{copyDeleteIntentSQL, copyInsertNodeSQL, copyInsertEventSQL} {
		if stmts[i], err = tx.PrepareContext(ctx, text); err != nil {
			return res, fmt.Errorf("prepare the copy's statements: %w", err)
		}
		defer func() { _ = stmts[i].Close() }()
	}
	del, ins, ev := stmts[0], stmts[1], stmts[2]
	for _, c := range objs {
		out, err := del.ExecContext(ctx, c.key)
		if err != nil {
			return res, fmt.Errorf("delete the upload intent: %w", err)
		}
		if n, err := out.RowsAffected(); err != nil || n != 1 {
			return res, errIntentGone
		}
	}
	var used map[string]bool
	for _, it := range part {
		n := it.n
		var c copied
		if !n.IsDir {
			var ok bool
			if c, ok = objs[n.ID]; !ok {
				continue // skipped: gone meanwhile
			}
		}
		top := &r.plan.tops[it.top]
		isTop := n.ID == top.src.Node.ID
		var parent sql.NullString
		name := n.Name
		if isTop {
			parent = nullID(targetID)
			if used == nil {
				names, err := q.ListChildNames(ctx, store.ListChildNamesParams{SpaceID: fa.Space.ID, ParentID: parent})
				if err != nil {
					return res, fmt.Errorf("list names in %q: %w", targetID, err)
				}
				used = make(map[string]bool, len(names))
				for _, nm := range names {
					used[nm] = true
				}
			}
			// A replace made now, in the last transaction (never before:
			// a copy cancelled or failed leaves the item there).
			if top.choice == moveReplace && last {
				replaced, _, err := r.replace(ctx, q, u, fa, top, now) // managed: no disk to bring back
				if err != nil {
					return res, err
				}
				if replaced {
					delete(used, name)
				}
			}
			if used[name] {
				name = files.UniqueName(name, n.IsDir, func(s string) bool { return used[s] })
			}
			used[name] = true
		} else {
			pid := res.newID[n.ParentID.String]
			if pid == "" {
				pid = r.newID[n.ParentID.String]
			}
			if pid == "" {
				continue // its folder is not in the copy
			}
			parent = nullID(pid)
			res.children[pid]++
		}
		id := uuid.NewString()
		key := sql.NullString{String: c.key, Valid: !n.IsDir}
		sha := sql.NullString{String: c.sha, Valid: c.sha != ""}
		size := sql.NullInt64{Int64: c.size, Valid: !n.IsDir}
		thumb := initialThumbState(n.IsDir, c.mime)
		if _, err := ins.ExecContext(ctx, id, fa.Space.ID, parent, name, n.IsDir, c.size, c.mime, key, sha,
			now.Unix(), n.UpdatedAt, thumb); err != nil {
			return res, fmt.Errorf("create the copy of %s: %w", n.ID, err)
		}
		if _, err := ev.ExecContext(ctx, id, fa.Space.ID, key, size, now.Unix(), nullUser(u.ID)); err != nil {
			return res, fmt.Errorf("record the copy of %s: %w", n.ID, err)
		}
		res.newID[n.ID] = id
		if isTop {
			res.made[it.top] = store.Node{ID: id, SpaceID: fa.Space.ID, ParentID: parent, Name: name, IsDir: n.IsDir,
				Size: c.size, Mime: c.mime, ObjectKey: key, Sha256: sha, CreatedAt: now.Unix(), UpdatedAt: n.UpdatedAt,
				ThumbState: thumb}
		}
	}
	if last && !single {
		if err := r.replaceLate(ctx, tx, q, u, fa, res, now); err != nil {
			return res, err
		}
	}
	if r.taskID != 0 {
		// A task records in this transaction what a stop after it must
		// find: the files committed so far and the top-level items made
		// (a copy cut keeps them, Cleanup names them), or the whole report
		// once the copy is whole (Run then copies nothing again).
		rep := r.rep
		rep.Items, rep.Done = []copyItemJSON{}, last
		for _, c := range objs {
			rep.Copied++
			rep.Bytes += c.size
		}
		for i, n := range r.made {
			if m, ok := res.made[i]; ok {
				n = m
			}
			switch {
			case n.ID == "":
			case last:
				if !rep.Blind {
					rep.Items = append(rep.Items, copyItemJSON{ID: n.ID, Name: n.Name})
				}
			default:
				rep.Partial = append(rep.Partial, n.ID)
			}
		}
		body, _ := json.Marshal(rep) //nolint:errchkjson // plain struct
		if err := q.SetTaskResult(ctx, store.SetTaskResultParams{Result: sql.NullString{String: string(body), Valid: true}, ID: r.taskID}); err != nil {
			return res, err
		}
	}
	return res, nil
}

// replaceLate is "replace" for the top-level items an earlier chunk made
// under a free name: the item there goes to the trash, then the copy takes
// its name (a rename in the history).
func (r *copyRun) replaceLate(ctx context.Context, tx *sql.Tx, q *store.Queries, u store.User, fa folderAccess,
	res copyCommit, now time.Time,
) error {
	for i := range r.plan.tops {
		top := &r.plan.tops[i]
		made := r.made[i]
		if top.choice != moveReplace || made.ID == "" {
			continue
		}
		if _, fresh := res.made[i]; fresh {
			continue // made in this transaction: replaced already
		}
		replaced, _, err := r.replace(ctx, q, u, fa, top, now) // managed: no disk to bring back
		if err != nil || !replaced {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET name = ? WHERE id = ?`, top.src.Node.Name, made.ID); err != nil {
			return fmt.Errorf("name the copy %s: %w", made.ID, err)
		}
		old := made.Name
		made.Name = top.src.Node.Name
		r.made[i] = made
		if err := recordEvent(ctx, q, nodeEvent{Node: made, Type: "rename", OldParentID: made.ParentID,
			OldName: sql.NullString{String: old, Valid: true}, UserID: u.ID, At: now}); err != nil {
			return err
		}
	}
	return nil
}

// replace puts in the trash the item a "replace" takes the place of, read
// again now: when the name is free or another item holds it, nothing is
// trashed (the copy keeps a free name). In a mounted space it also returns
// what brings the item back from .trash on the disk, for the caller to run
// when the transaction does not commit (trashLive).
func (r *copyRun) replace(ctx context.Context, q *store.Queries, u store.User, fa folderAccess, top *copyTop,
	now time.Time,
) (bool, func(context.Context), error) {
	there, ok, err := takenBy(ctx, q, fa, top.src.Node.Name)
	if err != nil {
		return false, nil, err
	}
	if !ok || there.Node.ID != top.there.Node.ID {
		return false, nil, nil
	}
	if err := canChangeNode(there); err != nil {
		return false, nil, err
	}
	back, err := r.s.trashLive(ctx, q, there, u.ID, now)
	return err == nil, back, err
}

// nullUser is a user id for a nullable column.
func nullUser(id int64) sql.NullInt64 { return sql.NullInt64{Int64: id, Valid: id != 0} }

// copyGone reports whether the node n of the plan, read again now (cur,
// err), is gone for the copy: deleted, trashed, or moved to another folder
// since the plan, where the caller's rights were never read (REV98-A, 2 of
// PR #109).
func copyGone(n, cur store.Node, err error) bool {
	return errors.Is(err, sql.ErrNoRows) || (err == nil && (cur.DeletedAt.Valid || cur.ParentID != n.ParentID))
}

// copyFile writes the copy of the file n, read again first: a file trashed,
// deleted or moved meanwhile is skipped ("gone"); one whose object went
// (replaced meanwhile) is read again once and its new content copied.
func (r *copyRun) copyFile(ctx context.Context, top int, n store.Node) (copied, bool, error) {
	cur, err := r.s.q.GetNode(ctx, n.ID)
	for try := 0; try < 2; try++ {
		if copyGone(n, cur, err) {
			break
		}
		if err != nil {
			return copied{}, false, fmt.Errorf("read %s: %w", n.ID, err)
		}
		c, err2 := r.copyBytes(ctx, top, cur)
		if err2 == nil {
			r.tick(c.size)
			return c, true, nil
		}
		if !errors.Is(err2, storage.ErrNotFound) && !errors.Is(err2, fs.ErrNotExist) {
			return copied{}, false, err2
		}
		prev := cur.ObjectKey
		cur, err = r.s.q.GetNode(ctx, n.ID)
		if err == nil && cur.ObjectKey == prev && !r.plan.tops[top].mounted {
			break // the same object, gone: nothing to copy
		}
	}
	r.rep.skip(n.Name, "gone")
	r.tick(0)
	return copied{}, false, nil
}

// copyBytes writes the content of the file cur under a new key, recorded
// first as an intent of the copy.
func (r *copyRun) copyBytes(ctx context.Context, top int, cur store.Node) (copied, error) {
	key := uuid.NewString()
	if err := r.s.beginStoring(ctx, key, copyIntent(r.id)); err != nil {
		return copied{}, fmt.Errorf("copy: %w", err)
	}
	r.keys = append(r.keys, key)
	// The storage copies the object itself when it can: s.storage is a
	// *storage.Holder, whose Copy hands the copy to the current storage
	// (copy_file_range, S3 CopyObject or ComposeObject), or reads the object
	// and puts it back. A file of a mounted space is read from its disk.
	var n int64
	var err error
	if c, ok := r.s.storage.(storage.Copier); ok && !r.plan.tops[top].mounted {
		n, err = c.Copy(ctx, cur.ObjectKey.String, key)
		if errors.Is(err, storage.ErrObjectChanged) {
			// The encryption pass replaced the source under the copy (V3):
			// once more, from its new form; the plain bytes are the same.
			n, err = c.Copy(ctx, cur.ObjectKey.String, key)
		}
	} else {
		var rc io.ReadCloser
		if rc, err = r.openSource(ctx, top, cur); err == nil {
			n, err = r.s.storage.Put(ctx, key, ctxReader{ctx: ctx, r: rc})
			_ = rc.Close()
		}
	}
	switch {
	case err == nil:
	case errors.Is(err, storage.ErrNotFound) || errors.Is(err, fs.ErrNotExist):
		// Nothing was written under key: its intent goes now.
		r.s.abandonObject(context.WithoutCancel(ctx), key)
		r.s.endStoring(key)
		r.keys = r.keys[:len(r.keys)-1]
		return copied{}, err
	case errors.Is(err, syscall.ENOSPC):
		return copied{}, errDiskFull
	default:
		return copied{}, fmt.Errorf("copy %s: %w", cur.ID, err)
	}
	c := copied{key: key, size: n, mime: cur.Mime}
	if !r.plan.tops[top].mounted && cur.Sha256.Valid && n == cur.Size {
		c.sha = cur.Sha256.String
	}
	return c, nil
}

// openSource opens the content of the file cur of the top-level item top.
func (r *copyRun) openSource(ctx context.Context, top int, cur store.Node) (io.ReadCloser, error) {
	if !r.plan.tops[top].mounted {
		return r.s.currentStorage().Open(ctx, cur.ObjectKey.String)
	}
	ms, err := r.s.openMount(cur.SpaceID)
	if err != nil {
		return nil, errSpaceOffline
	}
	return ms.Open(ctx, nodeRef(cur))
}

// toMounted copies into a mounted space: each top-level folder is written
// in its own stage, then every item is put in place at the end, the folders
// by a rename that never replaces anything and the files by the space's
// Write (whole or not at all), and the folder is scanned again so that the
// index shows them.
func (r *copyRun) toMounted(ctx context.Context) error {
	sp := r.plan.target.Space
	stager, err := copyStagerFor(r.s, sp.ID)
	if err != nil {
		return err
	}
	dir := relOf(r.plan.target.Folder)
	stages := make([]copyStage, len(r.plan.tops))
	got := make([]copyPlaced, len(r.plan.tops))
	placed := map[string]copyPlaced{}
	for _, p := range r.placed {
		placed[p.ID] = p
	}
	defer func() {
		for _, st := range stages {
			if st != nil {
				_ = st.Abort()
			}
		}
	}()
	for i, t := range r.plan.tops {
		if _, ok := placed[t.src.Node.ID]; ok || !t.src.Node.IsDir || copyReserved(t.src.Node.Name) {
			continue // in place since a run a stop cut, written alone or left out at the end
		}
		was := r.rep
		if stages[i], err = stager.CopyStage(ctx, dir, copyStageID(r.id, i)); err != nil {
			return diskError("stage the copy", err)
		}
		rel := map[string]string{}
		for _, n := range t.nodes {
			switch p, ok := rel[n.ParentID.String]; {
			case n.ID == t.src.Node.ID:
				rel[n.ID] = "" // the stage is the copied folder itself
			case !ok:
				continue
			case copyReserved(n.Name):
				r.rep.skip(n.Name, "reserved") // and all it holds
				if !n.IsDir {
					r.tick(0)
				}
				continue
			case p == "":
				rel[n.ID] = n.Name
			default:
				rel[n.ID] = p + "/" + n.Name
			}
			if n.IsDir {
				if _, err := stages[i].Mkdir(ctx, rel[n.ID], time.Unix(n.UpdatedAt, 0)); err != nil {
					return diskError("stage a folder", err)
				}
				continue
			}
			if err := ctx.Err(); err != nil {
				return err // a cancel acts between two files
			}
			if err := r.stageFile(ctx, stages[i], i, n, rel[n.ID]); err != nil {
				return err
			}
		}
		got[i] = r.rep.since(was)
	}
	if copyBeforeCommit != nil {
		copyBeforeCommit(ctx, 0)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	targetID := ""
	if r.plan.target.Folder != nil {
		targetID = r.plan.target.Folder.ID
	}
	// The names of the target are read once; each name an item takes is
	// added, and onDisk still takes the next one when the disk has it.
	used, err := usedNames(ctx, r.s.q, sp.ID, targetID)
	if err != nil {
		return err
	}
	names := make([]string, len(r.plan.tops))
	for i := range r.plan.tops {
		top := &r.plan.tops[i]
		if p, ok := placed[top.src.Node.ID]; ok {
			names[i] = p.Name
			used[p.Name] = true
			r.rep.add(p)
			continue
		}
		if copyReserved(top.src.Node.Name) {
			r.rep.skip(top.src.Node.Name, "reserved")
			continue
		}
		if err := ctx.Err(); err != nil {
			return err // a stop between two items: the next run places the rest
		}
		replaced := false
		if top.choice == moveReplace {
			var back func(context.Context)
			err := r.s.withTx(ctx, func(q *store.Queries) error {
				var e error
				replaced, back, e = r.replace(ctx, q, r.user, r.plan.target, top, r.s.now())
				return e
			})
			if err != nil {
				if back != nil {
					back(context.WithoutCancel(ctx)) // the trash did not commit (#111)
				}
				return err
			}
			if replaced {
				delete(used, top.src.Node.Name)
			}
		}
		written := true
		was := r.rep
		name, err := onDisk(dir, top.src.Node.Name, top.src.Node.IsDir, true, used, func(name string) error {
			if top.src.Node.IsDir {
				return stages[i].Commit(name)
			}
			var err error
			written, err = r.writeAlone(ctx, stager, i, name)
			return err
		})
		if replaced && (err != nil || !written) {
			// Nothing took the name of the item there, already in the trash
			// on the disk and in the index: it comes back to its place, on
			// both together (#110).
			r.unreplace(ctx, sp.ID, top.there)
			used[top.src.Node.Name] = true
		}
		if err != nil {
			return err
		}
		stages[i] = nil
		if written {
			used[name] = true
			names[i] = name
			p := got[i]
			if !top.src.Node.IsDir {
				p = r.rep.since(was)
			}
			p.ID, p.Name = top.src.Node.ID, name
			r.notePlaced(ctx, p)
		}
	}
	r.s.refreshListing(ctx, r.plan.target)
	for i, name := range names {
		if name == "" {
			continue
		}
		rows, err := r.s.q.ChildByName(ctx, store.ChildByNameParams{SpaceID: sp.ID, ParentID: nullID(targetID), Name: name})
		if err == nil && len(rows) > 0 {
			r.made[i] = rows[0]
		}
	}
	return nil
}

// unreplace puts back in its place the item there of the mounted space
// spaceID, which a "replace" sent to the trash in a transaction already
// committed, once the copy did not take its name (a failed placement, or a
// source gone meanwhile): the index and the disk together, the disk last,
// as for an upload (unreplaceMounted). When it cannot, the item stays in
// the trash on both sides, and the log says so.
func (r *copyRun) unreplace(ctx context.Context, spaceID int64, there nodeAccess) {
	ms, err := r.s.openMount(spaceID)
	if err != nil {
		r.s.logger.ErrorContext(ctx, "mounted space: the replaced file stays in the trash",
			slog.String("node", there.Node.ID), slog.String("error", err.Error()))
		return
	}
	r.s.unreplaceMounted(ctx, r.user, ms, dirRef(there.Parent.Folder), there.Node.ID)
}

// copyReserved reports whether name may not be written in a mounted space
// (".orrby-...": space.ErrReserved), though a managed space allows it: such
// an item is left out of a copy into one, with all it holds, and counted
// as "reserved", rather than failing the whole copy (REV98-A, 5 of PR #109).
func copyReserved(name string) bool { return errors.Is(space.ValidName(name), space.ErrReserved) }

// notePlaced records in the task's result that the top-level item p is in
// place in the mounted space, so that a run a stop cuts after it leaves it
// there instead of copying it again under "name (2)" (Run reads it back).
// A copy outside a task has nothing to record.
func (r *copyRun) notePlaced(ctx context.Context, p copyPlaced) {
	if r.rep.Blind {
		p.Name = "" // the run after a stop finds it by its source (ID)
	}
	r.placed = append(r.placed, p)
	if r.taskID == 0 {
		return
	}
	rep := r.head()
	rep.Placed = r.placed
	for _, pl := range r.placed {
		rep.Copied += pl.Copied
		rep.Bytes += pl.Bytes
	}
	body, _ := json.Marshal(rep) //nolint:errchkjson // plain struct
	bg := context.WithoutCancel(ctx)
	if err := r.s.q.SetTaskResult(bg, store.SetTaskResultParams{Result: sql.NullString{String: string(body), Valid: true}, ID: r.taskID}); err != nil {
		r.s.logger.ErrorContext(bg, "copy: record an item put in place", slog.Int64("task", r.taskID), slog.String("error", err.Error()))
	}
}

// writeAlone writes the file top-level item top under name in the target
// folder (the space's Write: whole or not at all, never replacing: a name
// taken is space.ErrExists). A source gone is skipped (false).
func (r *copyRun) writeAlone(ctx context.Context, stager copyStager, top int, name string) (bool, error) {
	n := r.plan.tops[top].src.Node
	cur, err := r.s.q.GetNode(ctx, n.ID)
	if copyGone(n, cur, err) {
		r.rep.skip(n.Name, "gone")
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", n.ID, err)
	}
	rc, err := r.openSource(ctx, top, cur)
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		r.rep.skip(n.Name, "gone")
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = rc.Close() }()
	_, e, err := stager.Write(ctx, dirRef(r.plan.target.Folder), name, ctxReader{ctx: ctx, r: rc}, space.WriteOptions{})
	if err != nil {
		return false, err
	}
	r.rep.Copied++
	r.rep.Bytes += e.Size
	r.tick(e.Size)
	return true, nil
}

// stageFile writes the file n at rel in st, or skips it when it is gone.
func (r *copyRun) stageFile(ctx context.Context, st copyStage, top int, n store.Node, rel string) error {
	cur, err := r.s.q.GetNode(ctx, n.ID)
	if copyGone(n, cur, err) {
		r.rep.skip(n.Name, "gone")
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", n.ID, err)
	}
	rc, err := r.openSource(ctx, top, cur)
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		r.rep.skip(n.Name, "gone")
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	e, err := st.Write(ctx, rel, ctxReader{ctx: ctx, r: rc}, time.Unix(cur.UpdatedAt, 0))
	if err != nil {
		return diskError("stage a file", err)
	}
	r.rep.Copied++
	r.rep.Bytes += e.Size
	r.tick(e.Size)
	return nil
}

// ---- Room ----

// reserveCopy checks that plan's bytes fit in the quota of the target and
// on its disk, counting the uploads, the addon objects and the other copies
// in progress, then holds them under id until release (as reserveAddonPut):
// two copies, or a copy and an upload, never take the same room.
func (s *Server) reserveCopy(ctx context.Context, id string, user store.User, plan copyPlan) (release func(), err error) {
	sp := plan.target.Space
	key := quotaUserFor(sp, user.ID)
	_, adopter := s.currentStorage().(storage.Adopter)
	local := adopter && !isMounted(sp)
	dir := s.uploadDir
	if isMounted(sp) {
		dir = ""
		if ms, err := s.openMount(sp.ID); err == nil {
			if rp, ok := ms.(rootPather); ok {
				dir = rp.RootPath()
			}
		}
	}
	u := &s.uploads
	u.mu.Lock()
	defer u.mu.Unlock()
	pending, err := s.pendingLocked()
	if err != nil {
		return nil, err
	}
	if err := s.quotaRoomLocked(ctx, pending, key, 0, plan.bytes, false); err != nil {
		return nil, err
	}
	if local || dir != "" && isMounted(sp) {
		freeSpace := u.freeSpace
		if freeSpace == nil {
			freeSpace = diskFree
		}
		free, err := freeSpace(dir)
		if err != nil {
			return nil, err
		}
		var owed uint64
		if local {
			owed = owedBytes(pending, s.now()) + u.derivedOwedLocked() + u.addonOwedLocked() + u.copyOwedLocked()
		} else {
			// The other copies and the uploads to the same mounted space.
			owed = s.mountOwedLocked(pending, id, sp.ID)
		}
		if !diskAllows(lessOwed(free, owed), plan.bytes) {
			return nil, errDiskFull
		}
	}
	if u.copies == nil {
		u.copies = map[string]*copyHold{}
	}
	hold := &copyHold{quotaUser: key, bytes: plan.bytes, local: local}
	if isMounted(sp) {
		hold.mountID = sp.ID
	}
	u.copies[id] = hold
	return func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		delete(u.copies, id)
	}, nil
}

// copyCommitted lowers the reservation of copy id by the bytes a chunk
// committed: they count in the quota's used bytes from now on.
func (s *Server) copyCommitted(id string, bytes int64) {
	s.uploads.mu.Lock()
	defer s.uploads.mu.Unlock()
	if h := s.uploads.copies[id]; h != nil {
		h.bytes = max(h.bytes-bytes, 0)
	}
}

// copyQuotaAtCommit checks, in a copy's transaction, that the bytes it
// writes fit in the quota of sp now (as checkQuotaAtFinish): a quota filled
// meanwhile by a path that reserves nothing fails the copy.
func copyQuotaAtCommit(ctx context.Context, q *store.Queries, sp store.Space, bytes int64) error {
	key := quotaUserFor(sp, 0)
	if key == 0 {
		return nil
	}
	st, err := quota.Load(ctx, q, quota.SubjectOfKey(key))
	if err != nil {
		return err
	}
	if st.Limit == nil || st.Mode == quota.Warn {
		return nil
	}
	if !st.Allows(st.Used, 0, bytes) {
		return errQuotaExceeded
	}
	return nil
}

// ---- Cleanup ----

// copyCleanup removes what copy id wrote and never committed: its objects
// with their intents, and its stages in a mounted space. What its task
// committed chunk by chunk, or put in place in a mounted space, stays: the
// task's result names it (copyKeep). Safe to call again.
func (s *Server) copyCleanup(ctx context.Context, id string, taskID int64, p copyParams) error {
	intents, err := s.q.ListUploadIntents(ctx)
	if err != nil {
		return fmt.Errorf("list upload intents: %w", err)
	}
	var keys []string
	for _, in := range intents {
		if in.UploadID != copyIntent(id) || s.isStoring(in.ObjectKey) {
			continue
		}
		if err := s.withTx(ctx, func(q *store.Queries) error { return intentToPendingDelete(ctx, q, in.ObjectKey, s.now()) }); err != nil {
			return err
		}
		keys = append(keys, in.ObjectKey)
	}
	s.deleteQueuedBlobs(ctx, keys)
	if taskID != 0 {
		if err := s.copyKeep(ctx, taskID); err != nil {
			return err
		}
	}
	sp, err := s.q.GetSpace(ctx, p.Space)
	if err != nil || !isMounted(sp) {
		return nil //nolint:nilerr // a space gone holds no stage
	}
	dir := ""
	if p.Parent != "" {
		if n, err := s.q.GetNode(ctx, p.Parent); err == nil {
			dir = n.RelPath.String
		}
	}
	stager, err := copyStagerFor(s, sp.ID)
	if err != nil {
		return err
	}
	for i := range p.IDs {
		st, err := stager.CopyStage(ctx, dir, copyStageID(id, i))
		if err != nil {
			return diskError("open a stage", err)
		}
		if err := st.Abort(); err != nil {
			return diskError("remove a stage", err)
		}
	}
	return nil
}

// copyKeep names, in the result of task taskID, the top-level items its
// copy not finished keeps: those its chunks committed (Partial) still live,
// under their name now, and those put in place in a mounted space (Placed).
// Nothing of them is deleted: someone may have put files in them while
// they were being filled (REV98-B).
func (s *Server) copyKeep(ctx context.Context, taskID int64) error {
	rep, err := s.copyResult(ctx, taskID)
	if err != nil || rep.Done || len(rep.Partial)+len(rep.Placed) == 0 {
		return err
	}
	rep.Kept = nil
	for _, id := range rep.Partial {
		n, err := s.q.GetNode(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read the copy %s: %w", id, err)
		}
		if !n.DeletedAt.Valid {
			rep.Kept = append(rep.Kept, n.Name)
		}
	}
	for _, p := range rep.Placed {
		rep.Kept = append(rep.Kept, p.Name)
	}
	if rep.Blind {
		rep.Kept = nil
	}
	body, _ := json.Marshal(rep) //nolint:errchkjson // plain struct
	return s.q.SetTaskResult(ctx, store.SetTaskResultParams{Result: sql.NullString{String: string(body), Valid: true}, ID: taskID})
}
