package api

// The files.copy task: a copy too large for its request (copySync), made by
// the queue and followed in the Activity panel. Its Run reads the account
// and plans the copy again (every check of the route: the rights may have
// changed since it was queued), then copies. A run cut by a stop of Orrby
// starts again from its beginning by itself once Cleanup removed what it
// wrote and never committed (a copy asks no confirmation, unlike
// account.import); a large one whose chunks committed some of it keeps
// them, and fails rather than make a second copy beside them (errCopyCut).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// errCopyCut: a stop of Orrby cut a copy after some of its chunks
// committed; they stay, and Retry makes a whole copy.
var errCopyCut = errors.New("a stop of Orrby cut the copy: what it made stays")

// copyKind runs the copies (the queue's kind).
type copyKind struct{ s *Server }

func (copyKind) Kind() string { return copyKindName }

// Cleanup removes what a cut or failed run wrote (copyCleanup).
func (k copyKind) Cleanup(ctx context.Context, t addon.Task) error {
	p, err := decodeCopyParams(t.Params)
	if err != nil {
		return nil //nolint:nilerr // params no run could read: nothing was written
	}
	return k.s.copyCleanup(ctx, copyTaskID(t.ID), t.ID, p)
}

// Run copies, as the owner may now. A copy whose last transaction is made
// (Done: a stop of Orrby came between it and the end of the task) is not
// made again, nor one a stop cut between two chunks (errCopyCut).
func (k copyKind) Run(ctx context.Context, t addon.Task, progress func(float64)) (addon.TaskResult, error) {
	s := k.s
	p, err := decodeCopyParams(t.Params)
	if err != nil {
		return addon.TaskResult{}, &addon.TaskError{Code: "failed", Err: err}
	}
	was, err := s.copyResult(ctx, t.ID)
	switch {
	case err != nil:
		return addon.TaskResult{}, copyTaskError(err)
	case was.Done:
		return addon.TaskResult{OutputNodeID: p.Parent}, nil
	case len(was.Partial) > 0:
		return addon.TaskResult{}, copyTaskError(errCopyCut)
	}
	user, err := s.q.GetUserByID(ctx, int64(t.Owner))
	if err := copyOwnerAllowed(user, err); err != nil {
		return addon.TaskResult{}, copyTaskError(err)
	}
	user = RequestPerson(ctx, user)
	ctx = ContextWithUser(ctx, user)
	plan, err := s.planCopy(ctx, user, p.request(), true)
	if err != nil {
		return addon.TaskResult{}, copyTaskError(err)
	}
	run := s.newCopyRun(user, plan, copyTaskID(t.ID), t.ID, progress)
	if was.Count == 0 && len(was.Placed) == 0 {
		// A run with no result yet (a Retry empties it): the title's
		// words, before anything is copied.
		s.setCopyHead(ctx, t.ID, run.rep, false)
	}
	if isMounted(plan.target.Space) {
		// A stop may have cut a run after it put some items in place:
		// they stay, and the others are copied.
		run.placed = was.Placed
		run.plan.leaveOut(was.Placed)
	}
	if err := run.do(ctx); err != nil {
		return addon.TaskResult{}, copyTaskError(err)
	}
	if isMounted(plan.target.Space) {
		// No transaction makes a copy into a mounted space (its renames
		// do): the report is written here. A managed one wrote it in its
		// last transaction.
		rep := run.rep
		rep.Partial, rep.Done = nil, true
		body, _ := json.Marshal(rep) //nolint:errchkjson // plain struct
		bg := context.WithoutCancel(ctx)
		if serr := s.q.SetTaskResult(bg, store.SetTaskResultParams{Result: sql.NullString{String: string(body), Valid: true}, ID: t.ID}); serr != nil {
			s.logger.ErrorContext(bg, "copy: record the summary", slog.Int64("task", t.ID), slog.String("error", serr.Error()))
		}
	}
	return addon.TaskResult{OutputNodeID: p.Parent}, nil
}

// setCopyHead writes head as the result of task taskID, only over none
// when onlyOverNone (the queue's: a run already started keeps its own).
func (s *Server) setCopyHead(ctx context.Context, taskID int64, head copyReport, onlyOverNone bool) bool {
	body, _ := json.Marshal(head) //nolint:errchkjson // plain struct
	query := `UPDATE tasks SET result = ? WHERE id = ?`
	if onlyOverNone {
		query += ` AND result IS NULL`
	}
	bg := context.WithoutCancel(ctx)
	out, err := s.db.ExecContext(bg, query, string(body), taskID)
	if err != nil {
		s.logger.ErrorContext(bg, "copy: record the title", slog.Int64("task", taskID), slog.String("error", err.Error()))
		return false
	}
	n, err := out.RowsAffected()
	return err == nil && n == 1
}

// copyResult reads task taskID's report as its runs left it (empty when
// there is none).
func (s *Server) copyResult(ctx context.Context, taskID int64) (copyReport, error) {
	var rep copyReport
	t, err := s.q.GetTask(ctx, taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return rep, nil
	}
	if err != nil {
		return rep, fmt.Errorf("read task %d: %w", taskID, err)
	}
	if t.Result.Valid && json.Unmarshal([]byte(t.Result.String), &rep) != nil {
		return copyReport{}, nil
	}
	return rep, nil
}

// leaveOut takes the top-level items already in place (placed) out of what
// the copy reserves and measures its progress against; they stay in tops,
// for the report.
func (p *copyPlan) leaveOut(placed []copyPlaced) {
	ids := map[string]bool{}
	for _, pl := range placed {
		ids[pl.ID] = true
	}
	for _, t := range p.tops {
		if !ids[t.src.Node.ID] {
			continue
		}
		for _, n := range t.nodes {
			if !n.IsDir {
				p.files--
				p.bytes -= n.Size
			}
		}
		p.nodes -= len(t.nodes)
	}
	p.files, p.bytes, p.nodes = max(p.files, 0), max(p.bytes, 0), max(p.nodes, 0)
}

// copyOwnerAllowed is uploaderStillAllowed for the account a copy is made
// for: one deleted is refused as one disabled (forbidden), never taken for
// a source gone (REV98-A, 3 of PR #109). deleteUser stops none of its
// tasks: a copy under way stops at its next transaction, here.
func copyOwnerAllowed(u store.User, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return errForbidden
	}
	return uploaderStillAllowed(u, err)
}

// copyTaskError is the code a failed copy shows (R7 of #98).
func copyTaskError(err error) error {
	code := "failed"
	switch {
	case errors.Is(err, errNodeNotFound):
		code = "source_gone"
	case errors.Is(err, errParentInvalid), errors.Is(err, errCopyGone):
		code = "target_gone"
	case errors.Is(err, errForbidden), errors.Is(err, errUploadForbidden), errors.Is(err, errInsideSource),
		errors.Is(err, errReplaceOwnFolder):
		code = "forbidden"
	case errors.Is(err, errQuotaExceeded):
		code = "quota_exceeded"
	case errors.Is(err, errDiskFull), errors.Is(err, ErrNoRoom):
		code = "no_space"
	case errors.Is(err, storage.ErrUnavailable):
		code = "storage_unavailable"
	case errors.Is(err, errSpaceOffline):
		code = "space_offline"
	case errors.Is(err, errCopyTooLarge):
		code = "copy_too_large"
	case errors.Is(err, errCopyCut):
		// Its own code: Activity says a restart cut it and what it kept
		// (ESS98, weak 3).
		code = "interrupted"
	}
	return &addon.TaskError{Code: code, Err: err}
}
