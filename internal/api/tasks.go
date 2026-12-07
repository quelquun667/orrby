package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/tasks"
)

// The task queue's routes (#228): the caller's own tasks only. Who may see,
// cancel or retry a task is tasks.Decide; these handlers plug it in.

// taskNode is a file a task works on or made, as the caller may see it.
type taskNode struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	ParentID *string `json:"parentId"`
	SpaceID  int64   `json:"spaceId"`
}

type taskJSON struct {
	ID         int64     `json:"id"`
	Kind       string    `json:"kind"`
	State      string    `json:"state"`
	Progress   float64   `json:"progress"`
	ErrorCode  *string   `json:"errorCode"`
	CreatedAt  int64     `json:"createdAt"`
	StartedAt  *int64    `json:"startedAt"`
	FinishedAt *int64    `json:"finishedAt"`
	Input      *taskNode `json:"input"`
	Output     *taskNode `json:"output"`
	// Result is what the task reports at its end (an import's summary,
	// importReportJSON), absent for the kinds that report nothing.
	Result json.RawMessage `json:"result,omitempty"`
}

// Tasks returns the task queue, where the kinds register (#229).
func (s *Server) Tasks() *tasks.Queue { return s.tasks }

// TaskWorker runs the task queue until ctx ends, once the spool files an
// import cut by a stop left are gone (cleanImportSpool).
func (s *Server) TaskWorker(ctx context.Context) {
	s.cleanImportSpool()
	s.tasks.Work(ctx)
}

// PurgeTasks removes the tasks finished more than a week ago, and forgets
// the passphrases of the imports that will not run (forgetEndedImports).
func (s *Server) PurgeTasks(ctx context.Context) {
	s.forgetEndedImports(ctx)
	if n, err := s.tasks.Purge(ctx); err != nil && ctx.Err() == nil {
		s.logger.Error("purge the finished tasks", "error", err.Error())
	} else if n > 0 {
		s.logger.Info("finished tasks purged", "tasks", n)
	}
}

func viewerOf(u store.User) tasks.Viewer { return tasks.Viewer{ID: u.ID, Admin: u.IsAdmin} }

// listTasks answers GET /tasks?since=<ms>: the caller's tasks changed since
// the cursor of the last answer (all without it), and those still queued
// or running.
func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	u := currentSession(r).user
	var since int64
	if v := r.URL.Query().Get("since"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeValidation(w, "Invalid cursor.", map[string]string{"since": "invalid"})
			return
		}
		since = n
	}
	ts, cursor, err := s.tasks.List(r.Context(), u.ID, since)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]taskJSON, 0, len(ts))
	for _, t := range ts {
		out = append(out, s.taskView(r.Context(), u, t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": out, "cursor": cursor})
}

func (s *Server) cancelTask(w http.ResponseWriter, r *http.Request) {
	id, ok := taskID(w, r)
	if !ok {
		return
	}
	if err := s.tasks.Cancel(r.Context(), viewerOf(currentSession(r).user), id); err != nil {
		s.writeTaskError(w, r, err)
		return
	}
	// A queued import cancelled never runs: its passphrase goes now.
	s.forgetEndedImports(context.WithoutCancel(r.Context()))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) retryTask(w http.ResponseWriter, r *http.Request) {
	id, ok := taskID(w, r)
	if !ok {
		return
	}
	u := currentSession(r).user
	v := viewerOf(u)
	v.Token = RequestIsTokenOf(r.Context(), u.ID)
	if closed, err := s.taskAddonClosed(r.Context(), v, id); err != nil {
		s.internalError(w, r, err)
		return
	} else if closed {
		// #78: the answer of a kind whose addon is not running.
		s.writeTaskError(w, r, tasks.ErrConflict)
		return
	}
	t, err := s.tasks.Retry(r.Context(), v, id)
	if err != nil {
		s.writeTaskError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.taskView(r.Context(), u, t))
}

// taskAddonClosed reports whether the task id, one v may see, is of a kind
// whose addon ("<addon id>.<name>") is closed to its owner (#78): Retry
// then answers as for a kind not registered. A task v may not see, or that
// does not exist, is left to Retry, which tells them apart as before. The
// run itself is refused at its start by the addon host, whatever asked it.
func (s *Server) taskAddonClosed(ctx context.Context, v tasks.Viewer, id int64) (bool, error) {
	t, err := s.q.GetTask(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read task %d: %w", id, err)
	}
	if !tasks.Decide(v, t.OwnerID, t.State).See {
		return false, nil
	}
	addonID, _, ok := strings.Cut(t.Kind, ".")
	if !ok {
		return false, nil
	}
	allowed, err := s.AddonAllowed(ctx, t.OwnerID, addonID)
	return !allowed, err
}

func taskID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusNotFound, "not_found", "No such task.")
		return 0, false
	}
	return id, true
}

func (s *Server) writeTaskError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, tasks.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "No such task.")
	case errors.Is(err, tasks.ErrConflict):
		writeError(w, http.StatusConflict, "conflict", "The task can no longer do that.")
	case errors.Is(err, tasks.ErrTooMany):
		writeError(w, http.StatusTooManyRequests, "too_many_tasks", "Too many tasks are waiting. Wait for some to finish.")
	default:
		s.internalError(w, r, fmt.Errorf("task: %w", err))
	}
}

// taskView is a task for its owner. Its input and output show only while
// the owner may read them and they are not in the trash.
func (s *Server) taskView(ctx context.Context, u store.User, t store.Task) taskJSON {
	v := taskJSON{
		ID: t.ID, Kind: t.Kind, State: t.State, Progress: t.Progress, CreatedAt: t.CreatedAt,
		Input: s.taskNode(ctx, u, t.InputNodeID.String), Output: s.taskNode(ctx, u, t.OutputNodeID.String),
	}
	if t.ErrorCode.Valid {
		v.ErrorCode = &t.ErrorCode.String
	}
	if t.Result.Valid && json.Valid([]byte(t.Result.String)) {
		v.Result = json.RawMessage(t.Result.String)
	}
	if t.StartedAt.Valid {
		v.StartedAt = &t.StartedAt.Int64
	}
	if t.FinishedAt.Valid {
		v.FinishedAt = &t.FinishedAt.Int64
	}
	return v
}

func (s *Server) taskNode(ctx context.Context, u store.User, id string) *taskNode {
	if id == "" {
		return nil
	}
	na, err := accessNode(ctx, s.q, u, id)
	if err != nil || !canReadNode(na) || na.Node.DeletedAt.Valid {
		return nil
	}
	n := &taskNode{ID: na.Node.ID, Name: na.Node.Name, SpaceID: na.Node.SpaceID}
	if na.Node.ParentID.Valid {
		n.ParentID = &na.Node.ParentID.String
	}
	return n
}
