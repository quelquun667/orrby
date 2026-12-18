package api

// The move of the managed storage after setup (1.10.0): local to S3, S3 to
// local, S3 to another S3, while Orrby keeps running. The engine
// (internal/storagemove) copies, catches up, freezes the writes for a few
// seconds and switches; this file is what the API knows of it: the engine's
// methods (storageMover), the answers' shapes, and the facts CanStart
// judges. The routes are in storage_move_routes.go, what the engine gets
// from the server in storage_move_glue.go.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
	"github.com/quelquun667/orrby/internal/storagemove"
)

// storageMover is the engine of the move: storagemove.Engine through
// engineMover (storage_move_engine.go). Every method but Run and Status
// takes the administrator's id (0 for the command line) and answers the
// move's row once the action is taken; a refusal is one of the *apiError
// below (errMoveBadState, errMoveProblemsChanged, errOldIsCurrent,
// errOldUnreachable, errMoveStorageUnavailable, errBackupRunning,
// errMoveVaultLocked), as moveEngineError words it, which the routes send
// as they are.
type storageMover interface {
	// Run resumes the open move, then waits for work, until ctx ends.
	Run(ctx context.Context)
	// Start writes the target's keys to the vault and the move's row in
	// one transaction (s3 is nil for a local target), then wakes the loop.
	// The API judged CanStart just before, under storageMu.
	Start(ctx context.Context, by int64, target storagemove.Target, s3 *storage.S3Config) (store.StorageMove, error)
	Pause(ctx context.Context, by int64) (store.StorageMove, error)
	Resume(ctx context.Context, by int64) (store.StorageMove, error)
	// Cancel: actor is "admin" or "command" (the journal's by).
	Cancel(ctx context.Context, by int64, actor string) (store.StorageMove, error)
	Retry(ctx context.Context, by int64) (store.StorageMove, error)
	Approve(ctx context.Context, by int64, seen int64) (store.StorageMove, error)
	EraseOld(ctx context.Context, by int64) (store.StorageMove, error)
	ForgetOld(ctx context.Context, by int64) (store.StorageMove, error)
	// Status is the last move with its rate and time left (SecondsLeft -1
	// until known).
	Status(ctx context.Context) (storagemove.Status, error)
	// Running: a move is open before switched.
	Running() bool
}

var (
	errStorageMoveRunning = &apiError{status: http.StatusConflict, code: "storage_move_running",
		message: "A storage move is running: try again once it is over, or cancel it."}
	errMoveBadState = &apiError{status: http.StatusConflict, code: "move_bad_state",
		message: "The storage move is not in a state that allows this: read the page again."}
	errMoveProblemsChanged = &apiError{status: http.StatusConflict, code: "move_problems_changed",
		message: "More objects could not be read since the page was loaded: read the list again."}
	errMoveHistoryCap = &apiError{status: http.StatusConflict, code: "move_history_cap",
		message: "The cap of the old versions changes with this storage: confirm it (acceptHistoryCap)."}
	errOldIsCurrent = &apiError{status: http.StatusConflict, code: "old_is_current",
		message: "The old storage is the storage in use: it is not erased."}
	errOldUnreachable = &apiError{status: http.StatusConflict, code: "old_unreachable",
		message: "The old storage does not answer: try again later, or forget it."}
	errMoveStorageUnavailable = &apiError{status: http.StatusConflict, code: "storage_unavailable",
		message: "The storage in use does not answer: the old one is not erased, it may be the only copy."}
	errMoveVaultLocked = &apiError{status: http.StatusServiceUnavailable, code: "vault_locked",
		message: "The secrets store is locked: the S3 keys cannot be read or saved."}
	errNoMover = &apiError{status: http.StatusServiceUnavailable, code: "unavailable",
		message: "The storage move is not available on this server."}
	errNoStorageMove = &apiError{status: http.StatusNotFound, code: "not_found", message: "No storage move."}
)

// The refusals the command line tells apart (internal/control).
var (
	// ErrStorageMoveRunning: a move is open before switched (a backup, a
	// vault reset).
	ErrStorageMoveRunning error = errStorageMoveRunning
	// ErrStorageMoveNone: no move to cancel.
	ErrStorageMoveNone error = errNoStorageMove
	// ErrMoveBadState: the move is past what the action allows.
	ErrMoveBadState error = errMoveBadState
)

// ---- The answers ----

// moveSideDoc is source_json and target_json of a move: the S3 identity,
// never a key; '{}' for the local storage.
type moveSideDoc struct {
	Endpoint  string `json:"endpoint,omitempty"`
	Region    string `json:"region,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	Prefix    string `json:"prefix,omitempty"`
	PathStyle bool   `json:"path_style,omitempty"`
}

// storageSideJSON is StorageSide: where a storage is, never a key.
type storageSideJSON struct {
	Backend string             `json:"backend"`
	S3      *storageSideS3JSON `json:"s3,omitempty"`
}

type storageSideS3JSON struct {
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region"`
	Bucket    string `json:"bucket"`
	Prefix    string `json:"prefix"`
	PathStyle bool   `json:"pathStyle"`
}

func sideOf(kind, doc string) storageSideJSON {
	out := storageSideJSON{Backend: kind}
	if kind != storage.KindS3 {
		out.Backend = storage.KindLocal
		return out
	}
	var d moveSideDoc
	_ = json.Unmarshal([]byte(doc), &d) // a CHECK keeps it valid JSON
	out.S3 = &storageSideS3JSON{Endpoint: d.Endpoint, Region: d.Region, Bucket: d.Bucket, Prefix: d.Prefix, PathStyle: d.PathStyle}
	return out
}

// storageMoveJSON is StorageMove.
type storageMoveJSON struct {
	ID               int64           `json:"id"`
	State            string          `json:"state"`
	Source           storageSideJSON `json:"source"`
	Target           storageSideJSON `json:"target"`
	StartedAt        string          `json:"startedAt"`
	SwitchedAt       string          `json:"switchedAt,omitempty"`
	EndedAt          string          `json:"endedAt,omitempty"`
	TotalObjects     int64           `json:"totalObjects"`
	TotalBytes       int64           `json:"totalBytes"`
	DoneObjects      int64           `json:"doneObjects"`
	DoneBytes        int64           `json:"doneBytes"`
	BytesPerSec      *float64        `json:"bytesPerSec,omitempty"`
	SecondsLeft      *int64          `json:"secondsLeft,omitempty"`
	Reason           string          `json:"reason"`
	ReasonName       string          `json:"reasonName,omitempty"`
	Problems         int64           `json:"problems"`
	ProblemsAccepted int64           `json:"problemsAccepted"`
}

// oldStorageJSON is OldStorage: the source of a switched move, kept until
// it is erased or forgotten.
type oldStorageJSON struct {
	Side          storageSideJSON `json:"side"`
	Objects       int64           `json:"objects"`
	Bytes         int64           `json:"bytes"`
	KeptSince     string          `json:"keptSince"`
	Remind        bool            `json:"remind"`
	ErasedObjects int64           `json:"erasedObjects"`
	// Encrypted: the old storage is an S3 bucket whose files were encrypted
	// when the move started (1.12.0, a move from S3 to S3 in state on).
	Encrypted bool `json:"encrypted"`
}

// storageMoveResponse is GET /admin/storage/move (and the move's part of
// GET /admin/storage).
type storageMoveResponse struct {
	Move *storageMoveJSON `json:"move"`
	Old  *oldStorageJSON  `json:"old"`
}

func unixRFC3339(v int64) string { return time.Unix(v, 0).UTC().Format(time.RFC3339) }

func nullRFC3339(v sql.NullInt64) string {
	if !v.Valid {
		return ""
	}
	return unixRFC3339(v.Int64)
}

// moveJSON is a move's row as the API shows it; st adds the rate and the
// time left while the copy runs.
func (s *Server) moveJSON(ctx context.Context, m store.StorageMove, st *storagemove.Status) (*storageMoveJSON, error) {
	out := &storageMoveJSON{ID: m.ID, State: m.State, Source: sideOf(m.SourceKind, m.SourceJson),
		Target: sideOf(m.TargetKind, m.TargetJson), StartedAt: unixRFC3339(m.StartedAt),
		SwitchedAt: nullRFC3339(m.SwitchedAt), EndedAt: nullRFC3339(m.EndedAt),
		TotalObjects: m.TotalObjects, TotalBytes: m.TotalBytes, DoneObjects: m.DoneObjects, DoneBytes: m.DoneBytes,
		Reason: m.Reason, Problems: m.ProblemsCount, ProblemsAccepted: m.ProblemsAccepted}
	if st != nil && st.HasMove && st.Move.ID == m.ID && st.SecondsLeft >= 0 && storagemove.BeforeSwitch(storagemove.State(m.State)) {
		rate, left := st.BytesPerSec, st.SecondsLeft
		out.BytesPerSec, out.SecondsLeft = &rate, &left
	}
	if m.ReasonKey != "" {
		name, err := s.objectName(ctx, m.ReasonKey)
		if err != nil {
			return nil, err
		}
		out.ReasonName = name
	}
	return out, nil
}

// objectName is the name of the file whose object is key, "" when no node
// holds it (an old version, a thumbnail, a component's object).
func (s *Server) objectName(ctx context.Context, key string) (string, error) {
	name, err := s.q.StorageObjectName(ctx, sql.NullString{String: key, Valid: true})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// lastMove is the last move's row; ok false when there was never one.
func (s *Server) lastMove(ctx context.Context) (store.StorageMove, bool, error) {
	m, err := s.q.GetLastStorageMove(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return store.StorageMove{}, false, nil
	}
	return m, err == nil, err
}

// moveState is the move's part of the Storage page: the last move (with
// the engine's rate when it runs) and the old storage kept.
func (s *Server) moveState(ctx context.Context) (storageMoveResponse, error) {
	var out storageMoveResponse
	m, ok, err := s.lastMove(ctx)
	if err != nil || !ok {
		return out, err
	}
	var st *storagemove.Status
	if s.mover != nil && storagemove.BeforeSwitch(storagemove.State(m.State)) {
		if v, err := s.mover.Status(ctx); err == nil {
			st = &v
		}
	}
	if out.Move, err = s.moveJSON(ctx, m, st); err != nil {
		return out, err
	}
	out.Old, err = s.oldStorage(ctx, m)
	return out, err
}

// oldStorage is the old storage that m keeps: its source, from the switch
// until it is erased or forgotten; nil otherwise.
func (s *Server) oldStorage(ctx context.Context, m store.StorageMove) (*oldStorageJSON, error) {
	state := storagemove.State(m.State)
	if state != storagemove.Switched && state != storagemove.OldDeleting {
		return nil, nil
	}
	n, err := s.q.CountStorageMoveKeys(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	switched := time.Unix(m.SwitchedAt.Int64, 0)
	var reminded time.Time
	if m.RemindedAt.Valid {
		reminded = time.Unix(m.RemindedAt.Int64, 0)
	}
	return &oldStorageJSON{Side: sideOf(m.SourceKind, m.SourceJson), Objects: n.Objects, Bytes: anyInt64(n.Bytes),
		KeptSince: nullRFC3339(m.SwitchedAt), Remind: storagemove.RemindOld(state, switched, reminded, s.now()),
		ErasedObjects: m.OldErasedKeys, Encrypted: s.oldEncrypted(ctx, m)}, nil
}

// anyInt64 is a sum SQLite returns as int64 (coalesce(sum(x), 0)).
func anyInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case float64:
		return int64(n)
	}
	return 0
}

// ---- What CanStart judges ----

// moveTargetInput is StorageMoveTarget's target.
type moveTargetInput struct {
	Backend string   `json:"backend"`
	S3      *s3Input `json:"s3"`
}

// storageMoveTargetRequest is StorageMoveTarget (the check) and, with
// acceptHistoryCap, StorageMoveStart.
type storageMoveTargetRequest struct {
	Target           moveTargetInput `json:"target"`
	AcceptHistoryCap bool            `json:"acceptHistoryCap"`
}

// moveTarget is a target that passed the validation.
type moveTarget struct {
	t   storagemove.Target
	cfg *storage.S3Config // nil for local
}

// validMoveTarget validates the target of a check or a start: the field
// errors (target.backend, target.s3.*) when it is not valid. An S3 target
// needs a prefix (B7: without one it can be neither listed nor checked).
func (s *Server) validMoveTarget(ctx context.Context, in moveTargetInput) (moveTarget, map[string]string) {
	switch in.Backend {
	case storage.KindLocal:
		return moveTarget{t: storagemove.Target{Kind: storage.KindLocal}}, nil
	case storage.KindS3:
	default:
		return moveTarget{}, map[string]string{"target.backend": "invalid"}
	}
	cfg, fields := s.newStorageS3Config(ctx, in.S3, "target.s3.")
	if cfg.Prefix == "" {
		fields["target.s3.prefix"] = "required"
	}
	if len(fields) > 0 {
		return moveTarget{}, fields
	}
	id := cfg.Identity()
	return moveTarget{t: storagemove.Target{Kind: storage.KindS3, Endpoint: id.Endpoint, Bucket: id.Bucket, Prefix: id.Prefix},
		cfg: &cfg}, nil
}

// moveProbe is what the target answered: reached and empty (A5: our own
// orphans do not count), the S3 test's findings, our orphans there.
type moveProbe struct {
	reached, empty bool
	findings       []checkup.Finding
	orphans        int64
	ownOld         bool // the target is the erased old storage of an earlier move
}

// localMoveDir is where the local storage keeps its objects.
func (s *Server) localMoveDir() string { return filepath.Join(s.dataDir, "files") }

// probeMoveTarget tests the target, without any lock: S3 by the storage
// test, then both by listing it. It never writes but the S3 test's own
// object, deleted at once.
func (s *Server) probeMoveTarget(ctx context.Context, mt moveTarget) (moveProbe, error) {
	p := moveProbe{findings: []checkup.Finding{}}
	var st storage.Storage
	if mt.cfg == nil {
		dir := s.localMoveDir()
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return p, nil
		}
		f, err := os.CreateTemp(dir, ".orrby-move-check-*")
		if err != nil {
			return p, nil
		}
		_ = f.Close()
		_ = os.Remove(f.Name())
		l, err := s.factory.Local(dir)
		if err != nil {
			return p, nil
		}
		st = l
	} else {
		p.findings = s.testS3(ctx, *mt.cfg)
		if !noProblem(p.findings) {
			return p, nil
		}
		b, err := s.newS3(*mt.cfg)
		if err != nil {
			return p, nil
		}
		st = b
	}
	p.reached = true
	ls, ok := st.(storage.Lister)
	if !ok {
		return p, nil
	}
	own, endedAt, err := s.erasedOldOf(ctx, mt.t)
	if err != nil {
		return p, err
	}
	token, err := s.sweepSetting(ctx, sweepTokenSetting)
	if err != nil {
		return p, err
	}
	foreign := false
	lctx, cancel := context.WithTimeout(ctx, storageTestTimeout)
	defer cancel()
	if mt.cfg != nil {
		marked, err := s.parentMarked(lctx, *mt.cfg, token)
		if err != nil {
			// A marker that cannot be read is a target that cannot be judged.
			p.reached = false
			return p, nil
		}
		if marked {
			p.ownOld = own
			return p, nil
		}
	}
	err = ls.List(lctx, func(o storage.Listed) error {
		if !own {
			foreign = true
			return errStopListing
		}
		if o.Key == sweepMarkerKey {
			mark, err := readSweepMarker(lctx, st)
			if err != nil {
				return err
			}
			if mark != token {
				foreign = true
				return errStopListing
			}
			return nil
		}
		refs, err := s.q.BlobKeyRefs(lctx, sql.NullString{String: o.Key, Valid: true})
		if err != nil {
			return err
		}
		if refs.InUse > 0 || o.Info.ModTime.After(endedAt) {
			foreign = true
			return errStopListing
		}
		p.orphans++
		return nil
	})
	switch {
	case errors.Is(err, errStopListing):
	case err != nil:
		// A listing that fails is a target that cannot be judged.
		p.reached = false
		return p, nil
	}
	p.empty, p.ownOld = !foreign, own
	if foreign {
		p.orphans = 0
	}
	return p, nil
}

var errStopListing = errors.New("stop listing")

// parentMarked reports another installation's sweep marker at a prefix
// above the target's, up to the root of the bucket: the target lives inside
// that installation, which may take our objects for its own (A5, B-1 of the
// 1.10.0 review). A marker with our token is ours: our current storage
// there is refused by same_storage or prefix_overlap (an alias address
// escapes them, but the prefix rule leaves no key between the two levels),
// and an erased old storage of ours is no longer swept. It reads one object
// per level, at most one per segment of the prefix.
func (s *Server) parentMarked(ctx context.Context, cfg storage.S3Config, token string) (bool, error) {
	for _, parent := range storage.ParentPrefixes(cfg.Prefix) {
		c := cfg
		c.Prefix = parent
		st, err := s.newS3(c)
		if err != nil {
			return false, err
		}
		mark, err := readSweepMarker(ctx, st)
		if err != nil {
			return false, err
		}
		if mark != "" && mark != token {
			return true, nil
		}
	}
	return false, nil
}

// erasedOldOf reports whether t is the old storage an earlier move of this
// database erased (StorageMoveErasedSources), with when that move ended.
// A restored database has no move at all (restoreForgetsMoves): an old
// storage the backed-up server erased is not its own, so false, and the
// probe judges such a target as any other (refused unless empty), the safe
// side.
func (s *Server) erasedOldOf(ctx context.Context, t storagemove.Target) (bool, time.Time, error) {
	rows, err := s.q.StorageMoveErasedSources(ctx)
	if err != nil {
		return false, time.Time{}, err
	}
	for _, r := range rows {
		if r.SourceKind != t.Kind {
			continue
		}
		if t.Kind == storage.KindS3 {
			var d moveSideDoc
			if json.Unmarshal([]byte(r.SourceJson), &d) != nil {
				continue
			}
			id := storage.S3Config{Endpoint: d.Endpoint, Bucket: d.Bucket, Prefix: d.Prefix}.Identity()
			if id.Endpoint != t.Endpoint || id.Bucket != t.Bucket || id.Prefix != storage.NormalizePrefix(t.Prefix) {
				continue
			}
		}
		return true, time.Unix(r.EndedAt.Int64, 0), nil
	}
	return false, time.Time{}, nil
}

// moveFacts are the facts of the server for CanStart, read now (the
// caller holds storageMu for a start); p is the target's probe.
type moveFacts struct {
	f           storagemove.Facts
	totals      store.StorageMoveTotalsRow
	largestName string
	currentKind string
}

func (s *Server) readMoveFacts(ctx context.Context, mt moveTarget, p moveProbe) (moveFacts, error) {
	var out moveFacts
	_, st := s.blobs.Current()
	f := storagemove.Facts{
		SourceReady:   st.State == storage.StateReady,
		VaultOpen:     s.secrets != nil && !s.secrets.Locked(),
		BackupRunning: s.backups.running() != nil,
		Target:        mt.t,
		TargetReached: p.reached,
		TargetEmpty:   p.empty,
		FreeBytes:     -1,
		FilesCrypt:    string(s.factory.Crypt().State()),
	}
	m, ok, err := s.lastMove(ctx)
	if err != nil {
		return out, err
	}
	if ok && storagemove.Open(storagemove.State(m.State)) {
		f.OpenMove = storagemove.State(m.State)
	}
	id, isS3, err := s.storageS3Identity(ctx)
	if err != nil {
		return out, err
	}
	out.currentKind = storage.KindLocal
	f.Source = storagemove.Target{Kind: storage.KindLocal}
	if isS3 {
		out.currentKind = storage.KindS3
		f.Source = storagemove.Target{Kind: storage.KindS3, Endpoint: id.Endpoint, Bucket: id.Bucket, Prefix: id.Prefix}
	}
	set, _, err := s.offsiteSettingsOf(ctx)
	if err != nil {
		return out, err
	}
	if set.Enabled {
		oid := set.identity()
		f.OffsiteOn, f.Offsite = true, storagemove.Target{Kind: storage.KindS3, Endpoint: oid.Endpoint, Bucket: oid.Bucket, Prefix: oid.Prefix}
	}
	if out.totals, err = s.q.StorageMoveTotals(ctx); err != nil {
		return out, err
	}
	if f.LargestObject, out.largestName, err = s.largestObject(ctx); err != nil {
		return out, err
	}
	if mt.t.Kind == storage.KindLocal {
		free, err := diskFree(s.localMoveDirOrData())
		if err != nil {
			free = 0
		}
		f.FreeBytes = int64(min(free, uint64(1<<62))) //nolint:gosec // G115: capped above
		f.NeedBytes = storagemove.NeedSpace(out.totals.Bytes, s.uploads.reservedBytes())
	} else {
		f.TargetMaxObject = storage.S3MaxObjectSize
	}
	out.f = f
	return out, nil
}

// localMoveDirOrData is the local target's folder, or the data folder while
// it does not exist (the same disk).
func (s *Server) localMoveDirOrData() string {
	if _, err := os.Stat(s.localMoveDir()); err == nil {
		return s.localMoveDir()
	}
	return s.dataDir
}

// largestObject is the largest object the database knows, with the name of
// its file ("" for a component's object).
func (s *Server) largestObject(ctx context.Context) (int64, string, error) {
	row, err := s.q.LargestStorageObject(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	return row.Size, row.Name, err
}

// moveHistoryCapOf is the cap of the old versions a storage of kind gives:
// the settings' own cap when they hold one (the purge keeps it whatever the
// storage, as Keeper.PrunedAtCap counts it), historyCapFor otherwise. A
// database that cannot say gives historyCapFor: the change is announced,
// and asked to be accepted, rather than hidden. Tests may replace it.
func (s *Server) moveHistoryCapOf(ctx context.Context, kind string) int64 {
	if s.testHookHistoryCap != nil {
		return s.testHookHistoryCap(kind)
	}
	if row, err := s.q.HistorySettings(ctx); err == nil && row.UnquotedMaxBytes != 0 {
		return row.UnquotedMaxBytes
	}
	return s.historyCapFor(ctx, kind)
}

// moveHistoryCapJSON is StorageMoveCheck.historyCap.
type moveHistoryCapJSON struct {
	From        int64 `json:"from"`
	To          int64 `json:"to"`
	PrunedBytes int64 `json:"prunedBytes"`
}

// moveHistoryCap is the change of the cap of the old versions, nil when it
// stays the same.
func (s *Server) moveHistoryCap(ctx context.Context, from, to string) (*moveHistoryCapJSON, error) {
	a, b := s.moveHistoryCapOf(ctx, from), s.moveHistoryCapOf(ctx, to)
	if a == b {
		return nil, nil
	}
	out := &moveHistoryCapJSON{From: a, To: b}
	if s.history != nil {
		n, err := s.history.PrunedAtCap(ctx, b)
		if err != nil {
			return nil, err
		}
		out.PrunedBytes = n
	}
	return out, nil
}

// moveRefusalError is the error a start sends for a refusal with its own
// code: 409 for a move or a backup running, 503 for the vault. nil for the
// others, sent as 422 move_refused (writeMoveRefused).
func moveRefusalError(refusal storagemove.Refusal) *apiError {
	switch refusal {
	case storagemove.RefuseMoveRunning:
		return errStorageMoveRunning
	case storagemove.RefuseBackupRunning:
		return errBackupRunning
	case storagemove.RefuseVaultLocked:
		return errMoveVaultLocked
	}
	return nil
}
