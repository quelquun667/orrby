package api

// What the engine of the encryption of the files (internal/filecryptmove)
// gets from the server (cryptHost, its Host), and the loop the scheduler
// runs (FilesCryptLoop): Boot after the server is open, then the engine's
// loop until the server stops.

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecryptmove"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// filesCrypt is the server's side of the encryption of the files: the
// engine. The engine writes the start's journal line itself, with the facts
// the route gives StartWith.
type filesCrypt struct {
	engine *filecryptmove.Engine
}

// newFilesCrypt builds the engine on s; its loop starts with the server's
// core tasks (FilesCryptLoop) and stops with them.
func newFilesCrypt(s *Server) *filesCrypt {
	return &filesCrypt{engine: filecryptmove.New(cryptHost{s: s}, filecryptmove.DefaultTuning())}
}

// cryptHost is the server as the engine sees it (filecryptmove.Host).
type cryptHost struct{ s *Server }

var _ filecryptmove.Host = cryptHost{}

func (h cryptHost) Queries() *store.Queries { return h.s.q }
func (h cryptHost) Holder() *storage.Holder { return h.s.blobs }
func (h cryptHost) Crypt() *storage.Crypt   { return h.s.factory.Crypt() }
func (h cryptHost) Logger() *slog.Logger    { return h.s.logger }
func (h cryptHost) Vault() *secrets.Store   { return h.s.secrets }
func (h cryptHost) Now() time.Time          { return h.s.now() }
func (h cryptHost) BackupRunning() bool     { return h.s.backups.running() != nil }

// InTx runs fn in one transaction of the server's database.
func (h cryptHost) InTx(ctx context.Context, fn func(q *store.Queries) error) error {
	return h.s.withTx(ctx, fn)
}

// HeavySlot is the heavy-job slot (ORRBY_HEAVY_JOBS) the storage move, the
// previews and the hashes share.
func (h cryptHost) HeavySlot(ctx context.Context) (func(), error) {
	return moveHost(h).HeavySlot(ctx)
}

// Audit records ev alone, as the storage move does.
func (h cryptHost) Audit(ctx context.Context, ev audit.Event) { moveHost(h).Audit(ctx, ev) }

// FilesCryptLoop resumes an open pass (Boot, once the server is open),
// then runs the engine until ctx ends (internal/app, startCoreTasks).
func (s *Server) FilesCryptLoop(ctx context.Context) {
	if s.filesCrypt == nil {
		<-ctx.Done()
		return
	}
	if ctx.Err() != nil {
		return // stopped before it began: nothing to resume
	}
	// Boot only reads the row and wakes the loop: a stop during it must
	// not log its reads as failed (a stop is not an error).
	s.filesCrypt.engine.Boot(context.WithoutCancel(ctx))
	s.filesCrypt.engine.Run(ctx)
}

// filesCryptRow reads the encryption's row; sql.ErrNoRows cannot happen
// after the migration 44 (one row, id 1).
func (s *Server) filesCryptRow(ctx context.Context) (store.FilesCrypt, error) {
	row, err := s.q.GetFilesCrypt(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return store.FilesCrypt{State: "off"}, nil
	}
	return row, err
}
