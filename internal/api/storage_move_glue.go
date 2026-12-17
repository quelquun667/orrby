package api

// What the engine of the storage move (internal/storagemove) gets from the
// server (moveHost, its Host), the loop the scheduler runs, and the
// command line's status and cancel (internal/control).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
	"github.com/quelquun667/orrby/internal/storagemove"
)

// moveHost is the server as the engine sees it (storagemove.Host).
type moveHost struct{ s *Server }

func (h moveHost) DB() *sql.DB                         { return h.s.db }
func (h moveHost) Queries() *store.Queries             { return h.s.q }
func (h moveHost) Holder() *storage.Holder             { return h.s.blobs }
func (h moveHost) Vault() *secrets.Store               { return h.s.secrets }
func (h moveHost) Logger() *slog.Logger                { return h.s.logger }
func (h moveHost) Now() time.Time                      { return h.s.now() }
func (h moveHost) DataDir() string                     { return h.s.dataDir }
func (h moveHost) Factory() *storage.Factory           { return h.s.factory }
func (h moveHost) BackupRunning() bool                 { return h.s.backups.running() != nil }
func (h moveHost) ReservedBytes() int64                { return h.s.uploads.reservedBytes() }
func (h moveHost) DiskFree(dir string) (uint64, error) { return diskFree(dir) }

// HeavySlot takes a heavy-job slot (ORRBY_HEAVY_JOBS), shared with the
// previews, the hashes and the addons.
func (h moveHost) HeavySlot(ctx context.Context) (func(), error) {
	if h.s.heavySlots == nil {
		return func() {}, nil
	}
	return h.s.heavySlots.Acquire(ctx)
}

// LockStorage takes storageMu, which the switch's transaction holds: no
// key change nor vault reset runs across it. Not in the contract's Host:
// the engine needs it for step 5 of the freeze.
func (h moveHost) LockStorage() (unlock func()) {
	h.s.storageMu.Lock()
	return h.s.storageMu.Unlock
}

// SweepToken is this database's sweep token, "" when it has none.
func (h moveHost) SweepToken(ctx context.Context) (string, error) {
	return h.s.sweepSetting(ctx, sweepTokenSetting)
}

func (h moveHost) WriteSweepMarker(ctx context.Context, st storage.Storage, token string) error {
	return writeSweepMarker(ctx, st, token)
}

// QueueDeletes queues keys for delete (one transaction), then deletes them
// on the storage in use: the cleanup after the switch (D4). The queue
// checks again that nothing names a key, and waits for a backup's hold.
func (h moveHost) QueueDeletes(ctx context.Context, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	now := h.s.now()
	if err := h.s.withTx(ctx, func(q *store.Queries) error { return queueBlobDeletes(ctx, q, keys, now) }); err != nil {
		return err
	}
	h.s.deleteQueuedBlobsWithin(ctx, keys, blobDeleteWait)
	return nil
}

// Audit records ev in the journal, alone (no request).
func (h moveHost) Audit(ctx context.Context, ev audit.Event) {
	if ev.At.IsZero() {
		ev.At = h.s.now()
	}
	if err := h.s.withTx(ctx, func(q *store.Queries) error { return audit.Record(ctx, q, ev) }); err != nil {
		h.s.logger.ErrorContext(ctx, "audit: storage move", "action", string(ev.Action), "error", err.Error())
	}
}

// writeSweepMarker writes the sweep's marker on st with token as it is
// (écart 9): unlike rollSweepMarker, the database's token does not change,
// so a cancelled move leaves the source's marker matching.
func writeSweepMarker(ctx context.Context, st storage.Storage, token string) error {
	if token == "" {
		return nil
	}
	if _, err := st.Put(ctx, sweepMarkerKey, strings.NewReader(token)); err != nil {
		return fmt.Errorf("write the marker: %w", err)
	}
	return nil
}

// StorageMoveLoop runs the engine until ctx ends: it resumes the open
// move, then waits for work (internal/app, startCoreTasks).
func (s *Server) StorageMoveLoop(ctx context.Context) {
	if s.mover == nil {
		<-ctx.Done()
		return
	}
	s.mover.Run(ctx)
}

// moveBlocksBackup reports whether a move keeps a backup from starting: one
// is open before switched, or the database cannot say (R7). It runs under
// the backup's lock (backupRunner.start).
func (s *Server) moveBlocksBackup() bool {
	_, ok, _ := s.moveBeforeSwitch(context.Background())
	return ok
}

// offsiteOverlapsMoveTarget reports whether the off-site copy's bucket id
// overlaps the S3 target of a move before its switch. A database that
// cannot say refuses (as if it overlapped).
func (s *Server) offsiteOverlapsMoveTarget(ctx context.Context, id storage.S3Identity) (bool, error) {
	m, ok, err := s.moveBeforeSwitch(ctx)
	if err != nil {
		return true, err
	}
	if !ok || m.TargetKind != storage.KindS3 {
		return false, nil
	}
	t := moveSideTarget(m.TargetKind, m.TargetJson)
	overlaps, _ := offsiteOverlap(true, storage.S3Identity{Endpoint: t.Endpoint, Bucket: t.Bucket, Prefix: t.Prefix}, id)
	return overlaps, nil
}

// storageChangeRefusal refuses a change of the S3 keys or a vault reset
// during a move before its switch (R7); vaultReset also while an old S3
// storage is kept, whose keys the vault holds (s3.old.*). Read under
// storageMu.
func (s *Server) storageChangeRefusal(ctx context.Context, vaultReset bool) error {
	if _, ok, err := s.moveBeforeSwitch(ctx); err != nil || ok {
		return errors.Join(err, errStorageMoveRunning)
	}
	if !vaultReset {
		return nil
	}
	old, err := s.setting(ctx, storage.SettingOldKind, "")
	if err != nil {
		return err
	}
	if old == storage.KindS3 {
		return errOldS3Kept
	}
	return nil
}

// errOldS3Kept: the vault holds the keys of the old S3 storage; a reset
// would lose them, and the old storage could only be emptied by hand.
var errOldS3Kept = &apiError{status: http.StatusConflict, code: "storage_move_running",
	message: "An old S3 storage is kept, whose keys the vault holds: erase or forget it before the reset."}

// ---- The command line: orrby storage status, orrby storage cancel ----

// StorageMoveStatus is what `orrby storage status` prints: never an
// endpoint, a prefix nor a key (R5).
type StorageMoveStatus struct {
	// None: no move ever, or the last one is closed (cancelled, its old
	// storage erased or forgotten).
	None         bool   `json:"none,omitempty"`
	State        string `json:"state,omitempty"`
	Reason       string `json:"reason,omitempty"`
	From         string `json:"from,omitempty"` // local or s3
	FromBucket   string `json:"fromBucket,omitempty"`
	To           string `json:"to,omitempty"`
	ToBucket     string `json:"toBucket,omitempty"`
	DoneObjects  int64  `json:"doneObjects,omitempty"`
	TotalObjects int64  `json:"totalObjects,omitempty"`
	DoneBytes    int64  `json:"doneBytes,omitempty"`
	TotalBytes   int64  `json:"totalBytes,omitempty"`
	// SecondsLeft is -1 when unknown.
	SecondsLeft int64     `json:"secondsLeft"`
	Problems    int64     `json:"problems,omitempty"`
	SwitchedAt  time.Time `json:"switchedAt,omitzero"`
	// OldBytes is the old storage's size, kept since SwitchedAt.
	OldBytes int64 `json:"oldBytes,omitempty"`
}

// StorageStatus answers `orrby storage status`.
func (s *Server) StorageStatus(ctx context.Context) (StorageMoveStatus, error) {
	out := StorageMoveStatus{SecondsLeft: -1}
	m, ok, err := s.lastMove(ctx)
	if err != nil {
		return out, err
	}
	if !ok || !storagemove.Open(storagemove.State(m.State)) {
		out.None = true
		return out, nil
	}
	src, dst := sideOf(m.SourceKind, m.SourceJson), sideOf(m.TargetKind, m.TargetJson)
	out.State, out.Reason, out.From, out.To = m.State, m.Reason, src.Backend, dst.Backend
	if src.S3 != nil {
		out.FromBucket = src.S3.Bucket
	}
	if dst.S3 != nil {
		out.ToBucket = dst.S3.Bucket
	}
	out.DoneObjects, out.TotalObjects, out.DoneBytes, out.TotalBytes = m.DoneObjects, m.TotalObjects, m.DoneBytes, m.TotalBytes
	out.Problems = m.ProblemsCount
	if m.SwitchedAt.Valid {
		out.SwitchedAt = time.Unix(m.SwitchedAt.Int64, 0)
	}
	if s.mover != nil && storagemove.BeforeSwitch(storagemove.State(m.State)) {
		if st, err := s.mover.Status(ctx); err == nil && st.HasMove && st.Move.ID == m.ID && st.SecondsLeft >= 0 {
			out.SecondsLeft = st.SecondsLeft
		}
	}
	if old, err := s.oldStorage(ctx, m); err != nil {
		return out, err
	} else if old != nil {
		out.OldBytes = old.Bytes
	}
	return out, nil
}

// StorageCancel answers `orrby storage cancel`: ErrStorageMoveNone without
// an open move, ErrMoveBadState when it is past what a cancel allows.
func (s *Server) StorageCancel(ctx context.Context, actor string) (StorageMoveStatus, error) {
	m, ok, err := s.lastMove(ctx)
	if err != nil {
		return StorageMoveStatus{}, err
	}
	if !ok || !storagemove.Open(storagemove.State(m.State)) {
		return StorageMoveStatus{}, ErrStorageMoveNone
	}
	if _, can := storagemove.Next(storagemove.State(m.State), storagemove.ActCancel); !can {
		return StorageMoveStatus{}, ErrMoveBadState
	}
	if s.mover == nil {
		return StorageMoveStatus{}, errNoMover
	}
	if _, err := s.mover.Cancel(ctx, 0, "command"); err != nil {
		return StorageMoveStatus{}, err
	}
	s.logger.WarnContext(ctx, "storage move cancelled from the command line", "by", actor)
	return s.StorageStatus(ctx)
}

// settingOldEncryptedMove is the id of the move whose source was an S3
// bucket encrypted when it started (1.12.0): its old storage stays
// encrypted until it is erased, whatever the state of the encryption
// becomes. A move does not start during a pass, nor to the local disk in
// state on, so the state read at the start is the one of every object of
// the source.
const settingOldEncryptedMove = "storage.old.encrypted_move"

// noteOldEncrypted records, at a move's start, whether its source is an
// encrypted S3 bucket. An error is logged: the old storage then shows as
// in the clear, which only drops the reminder to keep the recovery key.
func (s *Server) noteOldEncrypted(ctx context.Context, m store.StorageMove) {
	v := ""
	if m.SourceKind == storage.KindS3 && s.factory.Crypt().State() == filecrypt.StateOn {
		v = strconv.FormatInt(m.ID, 10)
	}
	if err := s.q.SetSetting(ctx, store.SetSettingParams{Key: settingOldEncryptedMove, Value: v}); err != nil {
		s.logger.ErrorContext(ctx, "storage move: note whether the source is encrypted", "error", err.Error())
	}
}

// oldEncrypted reports whether the old storage of m is an encrypted S3
// bucket (noteOldEncrypted).
func (s *Server) oldEncrypted(ctx context.Context, m store.StorageMove) bool {
	if m.SourceKind != storage.KindS3 {
		return false
	}
	v, err := s.setting(ctx, settingOldEncryptedMove, "")
	return err == nil && v == strconv.FormatInt(m.ID, 10)
}
