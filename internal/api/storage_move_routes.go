package api

// The routes of the storage move (1.10.0), under /api/v1/admin/storage/,
// administrators only. An API token is always refused there (tokens.go),
// and the start, the cancel, the approval, the erase and the forgetting of
// the old storage ask the password again (confirm.go).

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
	"github.com/quelquun667/orrby/internal/storagemove"
)

const (
	// moveProblemsPage is the problems one page lists; moveProblemsShown
	// the most the pages list in all (every problem is kept: A3).
	moveProblemsPage  = 100
	moveProblemsShown = 1000
	// moveProbeBytes is the object sent to an S3 target to measure the
	// rate, deleted at once.
	moveProbeBytes = 16 << 20
)

func (s *Server) storageMoveRoutes(r chi.Router) {
	r.Get("/storage/move", s.getStorageMove)
	r.Post("/storage/move/check", s.checkStorageMove)
	r.Post("/storage/move", s.startStorageMove)
	r.Post("/storage/move/pause", s.pauseStorageMove)
	r.Post("/storage/move/resume", s.resumeStorageMove)
	r.Post("/storage/move/retry", s.retryStorageMove)
	r.Post("/storage/move/cancel", s.cancelStorageMove)
	r.Post("/storage/move/approve", s.approveStorageMove)
	r.Get("/storage/move/problems", s.storageMoveProblems)
	r.Post("/storage/old/erase", s.eraseOldStorage)
	r.Post("/storage/old/forget", s.forgetOldStorage)
	r.Post("/storage/old/remind-later", s.remindOldStorageLater)
}

// GET /admin/storage/move.
func (s *Server) getStorageMove(w http.ResponseWriter, r *http.Request) {
	out, err := s.moveState(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// ---- The check and the start ----

// moveJudgement is a target judged: the facts, the probe, the refusal.
type moveJudgement struct {
	facts   moveFacts
	probe   moveProbe
	refusal storagemove.Refusal
}

// probeMatters: the refusal may change once the target is probed (the
// rows of CanStart from target_unreachable on), or there is none.
func probeMatters(r storagemove.Refusal) bool {
	switch r {
	case storagemove.RefuseNone, storagemove.RefuseNoSpace, storagemove.RefuseTooLarge:
		return true
	}
	return false
}

// judgeMove judges mt without any lock: the facts first with the target
// taken as reached and empty, then, when it matters, the target probed.
func (s *Server) judgeMove(ctx context.Context, mt moveTarget) (moveJudgement, error) {
	j := moveJudgement{probe: moveProbe{reached: true, empty: true, findings: []checkup.Finding{}}}
	var err error
	if j.facts, err = s.readMoveFacts(ctx, mt, j.probe); err != nil {
		return j, err
	}
	if j.refusal = storagemove.CanStart(j.facts.f); !probeMatters(j.refusal) {
		return j, nil
	}
	if j.probe, err = s.probeMoveTarget(ctx, mt); err != nil {
		return j, err
	}
	j.facts.f.TargetReached, j.facts.f.TargetEmpty = j.probe.reached, j.probe.empty
	j.refusal = storagemove.CanStart(j.facts.f)
	return j, nil
}

// moveEstimateJSON is StorageMoveCheck.estimate.
type moveEstimateJSON struct {
	Objects     int64    `json:"objects"`
	Bytes       int64    `json:"bytes"`
	BytesPerSec *float64 `json:"bytesPerSec,omitempty"`
	Seconds     *int64   `json:"seconds,omitempty"`
	FreeBytes   *int64   `json:"freeBytes,omitempty"`
	NeedBytes   *int64   `json:"needBytes,omitempty"`
}

type moveTooLargeJSON struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// storageMoveCheckJSON is StorageMoveCheck.
type storageMoveCheckJSON struct {
	Refusal      string              `json:"refusal"`
	Findings     []checkup.Finding   `json:"findings"`
	Estimate     moveEstimateJSON    `json:"estimate"`
	HistoryCap   *moveHistoryCapJSON `json:"historyCap,omitempty"`
	LastBackupAt string              `json:"lastBackupAt,omitempty"`
	TooLarge     *moveTooLargeJSON   `json:"tooLarge,omitempty"`
	Orphans      *int64              `json:"orphans,omitempty"`
}

// decodeMoveTarget reads and validates the body of a check or a start; it
// answers 400 or 422 itself.
func (s *Server) decodeMoveTarget(w http.ResponseWriter, r *http.Request) (storageMoveTargetRequest, moveTarget, bool) {
	var req storageMoveTargetRequest
	if !decodeJSON(w, r, &req) {
		return req, moveTarget{}, false
	}
	mt, fields := s.validMoveTarget(r.Context(), req.Target)
	if len(fields) > 0 {
		writeValidation(w, "Some settings of the new storage are invalid.", fields)
		return req, moveTarget{}, false
	}
	return req, mt, true
}

// POST /admin/storage/move/check: what a move to the target would do, and
// whether it may start. It writes nothing but the S3 test's own objects.
func (s *Server) checkStorageMove(w http.ResponseWriter, r *http.Request) {
	_, mt, ok := s.decodeMoveTarget(w, r)
	if !ok {
		return
	}
	release, ok := s.beginStorageTest(w, r)
	if !ok {
		return
	}
	defer release()
	ctx := r.Context()
	j, err := s.judgeMove(ctx, mt)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := storageMoveCheckJSON{Refusal: string(j.refusal), Findings: j.probe.findings,
		Estimate: moveEstimateJSON{Objects: j.facts.totals.Objects, Bytes: j.facts.totals.Bytes}}
	if mt.t.Kind == storage.KindLocal {
		free, need := j.facts.f.FreeBytes, j.facts.f.NeedBytes
		out.Estimate.FreeBytes, out.Estimate.NeedBytes = &free, &need
	} else if j.refusal == storagemove.RefuseNone && s.moveThroughput != nil {
		if rate, err := s.moveThroughput(ctx, *mt.cfg, moveProbeBytes); err == nil && rate > 0 {
			secs := int64(float64(j.facts.totals.Bytes) / rate)
			out.Estimate.BytesPerSec, out.Estimate.Seconds = &rate, &secs
		}
	}
	if out.HistoryCap, err = s.moveHistoryCap(ctx, j.facts.currentKind, mt.t.Kind); err != nil {
		s.internalError(w, r, err)
		return
	}
	if last, err := s.backupLastOK(ctx); err != nil {
		s.internalError(w, r, err)
		return
	} else if !last.IsZero() {
		out.LastBackupAt = last.UTC().Format(time.RFC3339)
	}
	if j.refusal == storagemove.RefuseTooLarge {
		out.TooLarge = &moveTooLargeJSON{Name: j.facts.largestName, Size: j.facts.f.LargestObject}
	}
	if j.probe.ownOld && j.probe.empty && j.probe.orphans > 0 {
		n := j.probe.orphans
		out.Orphans = &n
	}
	writeJSON(w, http.StatusOK, out)
}

// moveRefusedError is a refusal of CanStart at the start.
type moveRefusedError struct {
	refusal storagemove.Refusal
	name    string // object_too_large: the file
}

func (e *moveRefusedError) Error() string { return "move refused: " + string(e.refusal) }

// writeMoveError sends a start's error: a refusal with its own code as
// such, the others as 422 move_refused with details.refusal.
func (s *Server) writeMoveError(w http.ResponseWriter, r *http.Request, err error) {
	var mr *moveRefusedError
	if !errors.As(err, &mr) {
		s.writeTxError(w, r, err)
		return
	}
	if ae := moveRefusalError(mr.refusal); ae != nil {
		s.writeTxError(w, r, ae)
		return
	}
	type details struct {
		Refusal string `json:"refusal"`
		Name    string `json:"name,omitempty"`
	}
	type body struct {
		Error struct {
			Code    string  `json:"code"`
			Message string  `json:"message"`
			Details details `json:"details"`
		} `json:"error"`
	}
	var b body
	b.Error.Code, b.Error.Message = "move_refused", "The storage cannot be moved there: "+string(mr.refusal)+"."
	b.Error.Details = details{Refusal: string(mr.refusal), Name: mr.name}
	writeJSON(w, http.StatusUnprocessableEntity, b)
}

// POST /admin/storage/move: starts the move. The whole judgement is made
// again (nothing is kept from the check), its last part under storageMu
// with the backup's lock taken (R7).
func (s *Server) startStorageMove(w http.ResponseWriter, r *http.Request) {
	req, mt, ok := s.decodeMoveTarget(w, r)
	if !ok {
		return
	}
	if s.mover == nil {
		s.writeTxError(w, r, errNoMover)
		return
	}
	release, ok := s.beginStorageTest(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	j, err := s.judgeMove(ctx, mt)
	release()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if j.refusal != storagemove.RefuseNone {
		s.writeMoveError(w, r, &moveRefusedError{refusal: j.refusal, name: j.facts.largestName})
		return
	}
	if s.testHookMoveJudged != nil {
		s.testHookMoveJudged()
	}
	m, facts, err := s.launchMove(ctx, currentSession(r).user.ID, mt, j.probe, req.AcceptHistoryCap)
	if err != nil {
		s.writeMoveError(w, r, err)
		return
	}
	ev := moveStartedEvent(facts.currentKind, mt.t, facts.totals)
	if err := s.auditAlone(r, ev); err != nil {
		s.logger.ErrorContext(ctx, "audit: storage move started", "error", err.Error())
	}
	s.logger.InfoContext(ctx, "storage move started", "from", facts.currentKind, "to", mt.t.Kind,
		"admin", currentSession(r).user.Username)
	s.writeMoveRow(w, r, http.StatusAccepted, m)
}

// moveStartedEvent is the journal's line of a start: the kinds and the
// target's bucket, never its endpoint, prefix nor keys (R5).
func moveStartedEvent(from string, to storagemove.Target, totals store.StorageMoveTotalsRow) audit.Event {
	details := map[string]any{"from": from, "to": to.Kind, "objects": totals.Objects, "bytes": totals.Bytes}
	if to.Kind == storage.KindS3 {
		details["toBucket"] = to.Bucket
	}
	return audit.Event{Action: audit.StorageMoveStarted, Details: details,
		Target: audit.Target{Kind: audit.TargetStorage, ID: "move", Label: "move"}}
}

// launchMove judges the move again under storageMu, with moveStarting set
// under the backup's lock (no backup starts meanwhile, and none runs), then
// asks the engine to start it.
func (s *Server) launchMove(ctx context.Context, by int64, mt moveTarget, p moveProbe, acceptCap bool) (store.StorageMove, moveFacts, error) {
	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	if !s.backups.beginMove() {
		return store.StorageMove{}, moveFacts{}, errBackupRunning
	}
	defer s.backups.endMove()
	facts, err := s.readMoveFacts(ctx, mt, p)
	if err != nil {
		return store.StorageMove{}, facts, err
	}
	refusal := storagemove.CanStart(facts.f)
	if refusal != storagemove.RefuseNone {
		return store.StorageMove{}, facts, &moveRefusedError{refusal: refusal, name: facts.largestName}
	}
	hc, err := s.moveHistoryCap(ctx, facts.currentKind, mt.t.Kind)
	if err != nil {
		return store.StorageMove{}, facts, err
	}
	if hc != nil && !acceptCap {
		return store.StorageMove{}, facts, errMoveHistoryCap
	}
	m, err := s.mover.Start(ctx, by, mt.t, mt.cfg)
	return m, facts, err
}

// writeMoveRow answers {move} for m.
func (s *Server) writeMoveRow(w http.ResponseWriter, r *http.Request, status int, m store.StorageMove) {
	j, err := s.moveJSON(r.Context(), m, nil)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, status, map[string]any{"move": j})
}

// ---- The actions on a move ----

// moveConfirmRequest is the body of the cancel, the erase and the
// forgetting: confirm must be true.
type moveConfirmRequest struct {
	Confirm bool `json:"confirm"`
}

// decodeMoveConfirm answers 400 invalid_request without confirm.
func decodeMoveConfirm(w http.ResponseWriter, r *http.Request) bool {
	var req moveConfirmRequest
	if !decodeJSON(w, r, &req) {
		return false
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "invalid_request", "Confirm the action (confirm: true).")
		return false
	}
	return true
}

// moveAction runs an action of the engine on the last move when Next
// allows it from its state (the engine judges again): 409 move_bad_state
// otherwise, or without any move.
func (s *Server) moveAction(w http.ResponseWriter, r *http.Request, a storagemove.Action, status int,
	call func(ctx context.Context, by int64) (store.StorageMove, error)) {
	if s.mover == nil {
		s.writeTxError(w, r, errNoMover)
		return
	}
	ctx := r.Context()
	m, ok, err := s.lastMove(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if _, can := storagemove.Next(storagemove.State(m.State), a); !ok || !can {
		s.writeTxError(w, r, errMoveBadState)
		return
	}
	if m, err = call(ctx, currentSession(r).user.ID); err != nil {
		s.writeTxError(w, r, err)
		return
	}
	s.writeMoveRow(w, r, status, m)
}

func (s *Server) pauseStorageMove(w http.ResponseWriter, r *http.Request) {
	s.moveAction(w, r, storagemove.ActPause, http.StatusOK, func(ctx context.Context, by int64) (store.StorageMove, error) {
		return s.mover.Pause(ctx, by)
	})
}

func (s *Server) resumeStorageMove(w http.ResponseWriter, r *http.Request) {
	s.moveAction(w, r, storagemove.ActResume, http.StatusOK, func(ctx context.Context, by int64) (store.StorageMove, error) {
		return s.mover.Resume(ctx, by)
	})
}

func (s *Server) retryStorageMove(w http.ResponseWriter, r *http.Request) {
	s.moveAction(w, r, storagemove.ActRetry, http.StatusOK, func(ctx context.Context, by int64) (store.StorageMove, error) {
		return s.mover.Retry(ctx, by)
	})
}

// POST /admin/storage/move/cancel {confirm: true}.
func (s *Server) cancelStorageMove(w http.ResponseWriter, r *http.Request) {
	if !decodeMoveConfirm(w, r) {
		return
	}
	s.moveAction(w, r, storagemove.ActCancel, http.StatusAccepted, func(ctx context.Context, by int64) (store.StorageMove, error) {
		return s.mover.Cancel(ctx, by, "admin")
	})
}

// POST /admin/storage/move/approve {problems: <the number seen>}.
func (s *Server) approveStorageMove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Problems *int64 `json:"problems"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Problems == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Send the number of problems seen (problems).")
		return
	}
	seen := *req.Problems
	s.moveAction(w, r, storagemove.ActApprove, http.StatusOK, func(ctx context.Context, by int64) (store.StorageMove, error) {
		m, _, err := s.lastMove(ctx)
		if err != nil {
			return m, err
		}
		if m.ProblemsCount != seen {
			return m, errMoveProblemsChanged
		}
		return s.mover.Approve(ctx, by, seen)
	})
}

// moveProblemJSON is StorageMoveProblem.
type moveProblemJSON struct {
	Kind string `json:"kind"`
	What string `json:"what"`
	Name string `json:"name"`
}

// moveCursor is the opaque cursor of the problems' pages: how many were
// listed before, and the last key.
func moveCursor(shown int, key string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(shown) + "/" + key))
}

func parseMoveCursor(c string) (int, string, bool) {
	if c == "" {
		return 0, "", true
	}
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return 0, "", false
	}
	n, key, ok := strings.Cut(string(b), "/")
	shown, err := strconv.Atoi(n)
	if !ok || err != nil || shown < 0 || shown >= moveProblemsShown {
		return 0, "", false
	}
	return shown, key, true
}

// GET /admin/storage/move/problems?cursor=: the objects of the source that
// could not be read, 100 a page, the first 1000 in all.
func (s *Server) storageMoveProblems(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	m, ok, err := s.lastMove(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !ok {
		s.writeTxError(w, r, errNoStorageMove)
		return
	}
	shown, after, ok := parseMoveCursor(r.URL.Query().Get("cursor"))
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request", "The cursor is not one this list gave.")
		return
	}
	limit := min(moveProblemsPage, moveProblemsShown-shown)
	rows, err := s.q.ListStorageMoveProblems(ctx, store.ListStorageMoveProblemsParams{MoveID: m.ID, After: after, Limit: int64(limit) + 1})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	out := struct {
		Problems []moveProblemJSON `json:"problems"`
		Next     string            `json:"next,omitempty"`
	}{Problems: make([]moveProblemJSON, 0, len(rows))}
	for _, p := range rows {
		out.Problems = append(out.Problems, problemJSON(p))
	}
	if more && shown+len(rows) < moveProblemsShown {
		out.Next = moveCursor(shown+len(rows), rows[len(rows)-1].ObjectKey)
	}
	writeJSON(w, http.StatusOK, out)
}

// problemJSON says what holds a problem's object, by its name: never its
// key.
func problemJSON(p store.ListStorageMoveProblemsRow) moveProblemJSON {
	out := moveProblemJSON{Kind: p.Kind, What: "unknown"}
	switch {
	case p.NodeName != "":
		out.What, out.Name = "file", p.NodeName
	case p.VersionOf != "":
		out.What, out.Name = "version", p.VersionOf
	case p.ThumbOf != "":
		out.What, out.Name = "thumbnail", p.ThumbOf
	case p.AddonID != "":
		out.What, out.Name = "addon", p.AddonID
	}
	return out
}

// ---- The old storage ----

// moveSideTarget is a side of a move as CanStart and EraseOldVerdict see it.
func moveSideTarget(kind, doc string) storagemove.Target {
	if kind != storage.KindS3 {
		return storagemove.Target{Kind: storage.KindLocal}
	}
	var d moveSideDoc
	_ = json.Unmarshal([]byte(doc), &d)
	id := storage.S3Config{Endpoint: d.Endpoint, Bucket: d.Bucket, Prefix: d.Prefix}.Identity()
	return storagemove.Target{Kind: storage.KindS3, Endpoint: id.Endpoint, Bucket: id.Bucket, Prefix: id.Prefix}
}

// eraseRefusalError is the 409 of an EraseOldVerdict refusal.
func eraseRefusalError(r storagemove.Refusal) *apiError {
	switch r {
	case storagemove.RefuseNone:
		return nil
	case storagemove.RefuseBackupRunning:
		return errBackupRunning
	case storagemove.RefuseUnavailable:
		return errMoveStorageUnavailable
	case storagemove.RefuseOldIsCurrent:
		return errOldIsCurrent
	case storagemove.RefuseOldUnreachable:
		return errOldUnreachable
	}
	return errMoveBadState
}

// POST /admin/storage/old/erase {confirm: true}: EraseOldVerdict here (the
// engine judges again, then tests the old storage: old_unreachable), then
// the engine erases what it copied, after the listing checks of A1.
func (s *Server) eraseOldStorage(w http.ResponseWriter, r *http.Request) {
	if !decodeMoveConfirm(w, r) {
		return
	}
	if s.mover == nil {
		s.writeTxError(w, r, errNoMover)
		return
	}
	ctx := r.Context()
	m, ok, err := s.lastMove(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !ok {
		s.writeTxError(w, r, errMoveBadState)
		return
	}
	id, isS3, err := s.storageS3Identity(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	current := storagemove.Target{Kind: storage.KindLocal}
	if isS3 {
		current = storagemove.Target{Kind: storage.KindS3, Endpoint: id.Endpoint, Bucket: id.Bucket, Prefix: id.Prefix}
	}
	_, st := s.blobs.Current()
	verdict := storagemove.EraseOldVerdict(storagemove.State(m.State), moveSideTarget(m.SourceKind, m.SourceJson), current,
		st.State == storage.StateReady, s.backups.running() != nil)
	if ae := eraseRefusalError(verdict); ae != nil {
		s.writeTxError(w, r, ae)
		return
	}
	if m, err = s.mover.EraseOld(ctx, currentSession(r).user.ID); err != nil {
		s.writeTxError(w, r, err)
		return
	}
	s.writeMoveRow(w, r, http.StatusAccepted, m)
}

// POST /admin/storage/old/forget {confirm: true}: switched only (A7);
// nothing is erased on the old storage.
func (s *Server) forgetOldStorage(w http.ResponseWriter, r *http.Request) {
	if !decodeMoveConfirm(w, r) {
		return
	}
	if s.mover == nil {
		s.writeTxError(w, r, errNoMover)
		return
	}
	ctx := r.Context()
	m, ok, err := s.lastMove(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !ok || storagemove.State(m.State) != storagemove.Switched {
		s.writeTxError(w, r, errMoveBadState)
		return
	}
	if m, err = s.mover.ForgetOld(ctx, currentSession(r).user.ID); err != nil {
		s.writeTxError(w, r, err)
		return
	}
	j, err := s.moveJSON(ctx, m, nil)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, storageMoveResponse{Move: j})
}

// POST /admin/storage/old/remind-later: the reminder comes back in 30
// days.
func (s *Server) remindOldStorageLater(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	m, ok, err := s.lastMove(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !ok || storagemove.State(m.State) != storagemove.Switched {
		s.writeTxError(w, r, errMoveBadState)
		return
	}
	now := sql.NullInt64{Int64: s.now().Unix(), Valid: true}
	if err := s.q.SetStorageMoveReminded(ctx, store.SetStorageMoveRemindedParams{RemindedAt: now, ID: m.ID}); err != nil {
		s.internalError(w, r, err)
		return
	}
	m.RemindedAt = now
	old, err := s.oldStorage(ctx, m)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"old": old})
}
