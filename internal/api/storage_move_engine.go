package api

// The thin adapter between the routes of the storage move and its engine
// (internal/storagemove): it hands the engine the server (moveHost), passes
// a target's S3 keys as the engine takes them, and words every error of the
// engine as the API's answers (moveEngineError). Nothing else copies the
// engine's types by hand.

import (
	"context"
	"errors"
	"net/http"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/storage"
	"github.com/quelquun667/orrby/internal/storagemove"
)

// engineMover is storageMover over the real engine.
type engineMover struct {
	e *storagemove.Engine
	s *Server
}

// newEngineMover builds the engine on s; its loop starts with the server's
// core tasks (StorageMoveLoop) and stops with them.
func newEngineMover(s *Server) engineMover {
	return engineMover{e: storagemove.New(moveHost{s: s}), s: s}
}

// The engine finds storageMu through its own interface: without it, the
// switch's transaction would run unlocked (storage_move_engine_test.go).
var _ storagemove.StorageLocker = moveHost{}

func (m engineMover) Run(ctx context.Context) { m.e.Run(ctx) }

// Start passes cfg's keys, region and path style (which Target lacks) to the
// engine, as storagemove.S3Keys.
func (m engineMover) Start(ctx context.Context, by int64, t storagemove.Target, cfg *storage.S3Config) (store.StorageMove, error) {
	var keys *storagemove.S3Keys
	if cfg != nil {
		keys = &storagemove.S3Keys{AccessKey: cfg.AccessKey, SecretKey: cfg.SecretKey, Region: cfg.Region, PathStyle: cfg.PathStyle}
	}
	row, err := m.e.Start(ctx, by, t, keys)
	if err == nil {
		m.s.noteOldEncrypted(ctx, row)
	}
	return row, moveEngineError(err)
}

func (m engineMover) Pause(ctx context.Context, by int64) (store.StorageMove, error) {
	row, err := m.e.Pause(ctx, by)
	return row, moveEngineError(err)
}

func (m engineMover) Resume(ctx context.Context, by int64) (store.StorageMove, error) {
	row, err := m.e.Resume(ctx, by)
	return row, moveEngineError(err)
}

func (m engineMover) Cancel(ctx context.Context, by int64, actor string) (store.StorageMove, error) {
	row, err := m.e.Cancel(ctx, by, actor)
	return row, moveEngineError(err)
}

func (m engineMover) Retry(ctx context.Context, by int64) (store.StorageMove, error) {
	row, err := m.e.Retry(ctx, by)
	return row, moveEngineError(err)
}

func (m engineMover) Approve(ctx context.Context, by, seen int64) (store.StorageMove, error) {
	row, err := m.e.Approve(ctx, by, seen)
	return row, moveEngineError(err)
}

func (m engineMover) EraseOld(ctx context.Context, by int64) (store.StorageMove, error) {
	// Not during a pass of the encryption of the files, paused included
	// (A-M4): the erase lists the current storage too.
	st := filecrypt.Status{State: m.s.factory.Crypt().State()}
	if _, err := filecrypt.Next(st, filecrypt.Event{Kind: filecrypt.EvEraseOld}); err != nil {
		return store.StorageMove{}, filesCryptError(err)
	}
	row, err := m.e.EraseOld(ctx, by)
	return row, moveEngineError(err)
}

func (m engineMover) ForgetOld(ctx context.Context, by int64) (store.StorageMove, error) {
	row, err := m.e.ForgetOld(ctx, by)
	return row, moveEngineError(err)
}

func (m engineMover) Status(ctx context.Context) (storagemove.Status, error) {
	return m.e.Status(ctx)
}

func (m engineMover) Running() bool { return m.e.Running() }

// moveRefusedCode is the code of a start's refusal without a code of its
// own: the web reads details.refusal (and details.name for
// object_too_large).
const moveRefusedCode = "move_refused"

// moveEngineError words an error of the engine, or a start's refusal, as the
// API answers it: a start's refusal is 422 move_refused with
// details.refusal, but 409 for move_running and backup_running and 503 for
// vault_locked; an erase's refusal (EraseOldVerdict, judged again by the
// engine) is the 409 of its code; the engine's own errors are their codes.
// Any other error stays as it is (500). nil stays nil.
func moveEngineError(err error) error {
	if err == nil {
		return nil
	}
	var start *moveRefusedError
	var erase *storagemove.RefusedError
	switch {
	case errors.As(err, &start):
		if ae := moveRefusalError(start.refusal); ae != nil {
			return ae
		}
		// The routes give the largest file with every refusal; only
		// object_too_large is about it.
		name := ""
		if start.refusal == storagemove.RefuseTooLarge {
			name = start.name
		}
		return &apiError{status: http.StatusUnprocessableEntity, code: moveRefusedCode,
			message: "The storage cannot be moved there: " + string(start.refusal) + ".",
			details: moveRefusedDetails{Refusal: string(start.refusal), Name: name}}
	case errors.As(err, &erase):
		return eraseRefusalError(erase.Refusal)
	case errors.Is(err, storagemove.ErrNoMove), errors.Is(err, storagemove.ErrBadState):
		return errMoveBadState
	case errors.Is(err, storagemove.ErrProblemsChanged):
		return errMoveProblemsChanged
	case errors.Is(err, storagemove.ErrVaultLocked):
		return errMoveVaultLocked
	case errors.Is(err, storagemove.ErrOldUnreachable):
		return errOldUnreachable
	}
	return err
}

// moveRefusedDetails is the details of 422 move_refused.
type moveRefusedDetails struct {
	Refusal string `json:"refusal"`
	Name    string `json:"name,omitempty"`
}
