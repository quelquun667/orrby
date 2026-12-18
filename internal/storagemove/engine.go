package storagemove

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// Host is what the engine needs from the server (the API provides it).
type Host interface {
	DB() *sql.DB
	Queries() *store.Queries
	Holder() *storage.Holder
	Vault() *secrets.Store
	Logger() *slog.Logger
	Now() time.Time
	HeavySlot(ctx context.Context) (release func(), err error) // scheduler.Slots
	BackupRunning() bool
	ReservedBytes() int64                           // uploads, addon puts, copies
	DiskFree(dir string) (uint64, error)            // api.diskFree
	SweepToken(ctx context.Context) (string, error) // settings sweep.token, "" if none
	WriteSweepMarker(ctx context.Context, st storage.Storage, token string) error
	QueueDeletes(ctx context.Context, keys []string) error // queueBlobDeletes + deleteQueuedBlobsWithin
	Audit(ctx context.Context, ev audit.Event)
	DataDir() string
	// Factory builds the storages: the target and the current one by S3
	// (encrypted like the managed storage), the old one by S3Plain (A-M4).
	Factory() *storage.Factory
}

// StorageLocker is implemented by a Host that serializes the changes of the
// storage settings (the API's storageMu): the switch transaction runs under
// it, so a route that changes the S3 keys or resets the vault never runs
// between its reads and its commit. A Host without it runs the switch
// unlocked.
type StorageLocker interface {
	LockStorage() (unlock func())
}

// S3Keys are a target S3's keys, and the two fields of its config that
// Target does not hold. Never logged, never stored in the clear.
type S3Keys struct {
	AccessKey secrets.Value
	SecretKey secrets.Value
	Region    string
	PathStyle bool
}

// The errors of the engine's actions; the API words them.
var (
	ErrNoMove          = errors.New("storagemove: no storage move")                            // storage_move_none
	ErrBadState        = errors.New("storagemove: the move is not in a state for this action") // move_bad_state
	ErrProblemsChanged = errors.New("storagemove: the problems changed since they were read")  // move_problems_changed
	ErrVaultLocked     = errors.New("storagemove: the vault is locked")                        // vault_locked
	ErrOldUnreachable  = errors.New("storagemove: the old storage does not answer")            // old_unreachable
)

// Reasons are the words storage_move.reason takes: why a move is paused or
// failed, or why an erase stopped ("" for none). The web's StorageMoveReason
// is the same list (TestReasonsMatchWeb).
var Reasons = []string{"", "admin", "outage", "disk_full", "no_space", "freeze_timeout", "vault_locked",
	"target_refused", "target_mismatch", "source_refused", "erase_failed", "current_incomplete", "old_in_use"}

// RefusedError is EraseOld refused by EraseOldVerdict.
type RefusedError struct{ Refusal Refusal }

func (e *RefusedError) Error() string { return "storagemove: refused: " + string(e.Refusal) }

// MarkerKey is the object of the orphan sweep's marker (internal/api/orphans.go).
const MarkerKey = "00000000-0000-0000-0000-000000000000"

// Location is where a storage is: its kind and, for S3, its identity. It is
// the JSON of storage_move.source_json and target_json ("{}" for local):
// never a key.
type Location struct {
	Kind      string `json:"-"`
	Endpoint  string `json:"endpoint,omitempty"`
	Region    string `json:"region,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	Prefix    string `json:"prefix,omitempty"`
	PathStyle bool   `json:"path_style,omitempty"`
}

// ParseLocation reads a side of a storage_move row.
func ParseLocation(kind, raw string) (Location, error) {
	l := Location{Kind: kind}
	if kind == storage.KindS3 {
		if err := json.Unmarshal([]byte(raw), &l); err != nil {
			return l, fmt.Errorf("storagemove: %s side: %w", kind, err)
		}
		l.Kind = kind
	}
	return l, nil
}

// JSON is the row's form of l.
func (l Location) JSON() string {
	if l.Kind != storage.KindS3 {
		return "{}"
	}
	b, _ := json.Marshal(l) //nolint:errchkjson // strings and a bool
	return string(b)
}

// Target is l for CanStart and EraseOldVerdict.
func (l Location) Target() Target {
	return Target{Kind: l.Kind, Endpoint: l.Endpoint, Bucket: l.Bucket, Prefix: l.Prefix}
}

func (l Location) s3Config(access, secret secrets.Value) storage.S3Config {
	return storage.S3Config{
		Endpoint: l.Endpoint, Region: l.Region, Bucket: l.Bucket, Prefix: l.Prefix,
		PathStyle: l.PathStyle, AccessKey: access, SecretKey: secret,
	}
}

// The settings of the current S3 storage and of the old one, in the order
// endpoint, region, bucket, prefix, path_style.
var (
	currentS3Settings = [5]string{storage.SettingS3Endpoint, storage.SettingS3Region, storage.SettingS3Bucket,
		storage.SettingS3Prefix, storage.SettingS3PathStyle}
	oldS3Settings = [5]string{storage.SettingOldS3Endpoint, storage.SettingOldS3Region, storage.SettingOldS3Bucket,
		storage.SettingOldS3Prefix, storage.SettingOldS3PathStyle}
)

// readS3Location reads the five S3 settings names; a missing one is "".
func readS3Location(ctx context.Context, q *store.Queries, names [5]string) (Location, error) {
	l := Location{Kind: storage.KindS3}
	vals := [5]string{}
	for i, n := range names {
		v, err := q.GetSetting(ctx, n)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return l, err
		}
		vals[i] = v
	}
	l.Endpoint, l.Region, l.Bucket, l.Prefix = vals[0], vals[1], vals[2], vals[3]
	l.PathStyle, _ = strconv.ParseBool(vals[4])
	return l, nil
}

// Status is what the screens and orrby storage status show.
type Status struct {
	Move        store.StorageMove // the last move; zero when HasMove is false
	HasMove     bool
	BytesPerSec float64 // over the last minute; 0 until known
	SecondsLeft int64   // -1 until known
	Writing     int     // writes between BeginWrite and release
	Old         *OldStatus
}

// OldStatus is the old storage kept after a switch.
type OldStatus struct {
	Location Location
	Objects  int64
	Bytes    int64
	Remind   bool
}

// tuning holds the engine's limits; tests shorten the waits.
type tuning struct {
	workers       int
	lotObjects    int
	lotBytes      int64
	page          int64
	freezeWait    time.Duration
	lastPass      time.Duration
	idleCatchUp   time.Duration
	progressEvery time.Duration
	cancelRetry   time.Duration
	loopIdle      time.Duration
	backoff       []time.Duration
	// fenceGap is the least time between the gate closing and the fence's
	// write: an S3 that dates objects to the second then dates the fence
	// after every object Orrby wrote before the freeze (D-1).
	fenceGap time.Duration
}

func defaultTuning() tuning {
	return tuning{
		workers: 4, lotObjects: 256, lotBytes: 1 << 30, page: 1000,
		freezeWait: storage.FreezeWait, lastPass: 30 * time.Second, idleCatchUp: 5 * time.Second,
		progressEvery: 2 * time.Second, cancelRetry: 10 * time.Minute, loopIdle: time.Minute,
		backoff:  []time.Duration{time.Second, 4 * time.Second, 16 * time.Second},
		fenceGap: 1100 * time.Millisecond,
	}
}

// hooks let the tests act at set points; all nil in Orrby.
type hooks struct {
	betweenLots   func()
	beforeFreeze  func()
	lastPassQuery func(list string) error // after each list of the last pass
	beforeCommit  func(tx *sql.Tx) error
	beforeSwitch  func()          // after the fence, before the switch's transaction
	beforeBegin   func()          // the switch: after statAnnounced, before BEGIN
	switchTx      func(open bool) // the switch's transaction: true after BEGIN, false after COMMIT or ROLLBACK
	afterDropKey  func(key string)
	afterOldKeys  func()          // the erase: after the keys' Deletes, before the marker is read again
	target        storage.Storage // replaces the target built from the row
	old           storage.Storage // replaces the old storage built from the settings
	oldRoot       string          // the folder of the old local storage, with old
}

// Engine copies the managed storage to another one, freezes the writes a
// few seconds, switches, and later erases the old storage.
type Engine struct {
	h     Host
	t     tuning
	hooks hooks
	wake  chan struct{}
	stop  atomic.Bool // set by a pause or a cancel: no new copy starts

	mu         sync.Mutex
	samples    []Sample
	sampleMove int64
	cleaned    map[int64]bool // the targeted cleanup after this move's switch is done
	actMu      sync.Mutex     // one admin action at a time

	// For the tests.
	freezes      atomic.Int64 // freezes tried
	frozenCopies atomic.Int64 // objects copied under a freeze
}

// New returns the engine; Run starts its loop.
func New(h Host) *Engine {
	return &Engine{h: h, t: defaultTuning(), wake: make(chan struct{}, 1), cleaned: map[int64]bool{}}
}

func (e *Engine) poke() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *Engine) now() int64 { return e.h.Now().Unix() }

func (e *Engine) log() *slog.Logger { return e.h.Logger() }

func (e *Engine) localRoot() string { return filepath.Join(e.h.DataDir(), "files") }

// Run is the loop: it resumes the open move, then waits for work.
func (e *Engine) Run(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	e.restart(ctx)
	for {
		next := e.step(ctx)
		if next <= 0 {
			next = e.t.loopIdle
		}
		t := time.NewTimer(next)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-e.wake:
		case <-t.C:
		}
		t.Stop()
	}
}

// restart applies "restarted" to the open move: a freeze cut by a stop goes
// back to the catch-up (the gate lives in memory: it is open again, and the
// source is still in use). Next answers false for the states that stay.
func (e *Engine) restart(ctx context.Context) {
	m, err := e.h.Queries().GetOpenStorageMove(ctx)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			e.logReadError(ctx, err)
		}
		return
	}
	to, ok := Next(State(m.State), ActRestarted)
	if ok && to != State(m.State) {
		e.setState(ctx, m.ID, State(m.State), to, "", "")
	}
}

// logReadError writes a failed read of the open move as an error, except
// when it failed because Orrby is stopping (ctx ended, and the error is
// that end): a normal stop is not a fault.
func (e *Engine) logReadError(ctx context.Context, err error) {
	if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return
	}
	e.log().Error("storage move: read the open move", "err", err)
}

// step does the open move's work until it has to wait; it returns when to
// look again (0: at the next wake or after loopIdle).
func (e *Engine) step(ctx context.Context) time.Duration {
	m, err := e.h.Queries().GetOpenStorageMove(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return 0
	}
	if err != nil {
		e.logReadError(ctx, err)
		return time.Minute
	}
	switch State(m.State) {
	case Copying, CatchingUp:
		return e.active(ctx, m)
	case Cancelling:
		return e.cleanTarget(ctx, m)
	case Switched:
		e.mu.Lock()
		done := e.cleaned[m.ID]
		e.mu.Unlock()
		if !done {
			e.afterSwitch(ctx, m)
		}
	case OldDeleting:
		e.eraseOld(ctx, m)
	}
	return 0
}

// setState moves the row from one state to another, only if it is still in
// from: false when a route (or the engine) changed it first.
func (e *Engine) setState(ctx context.Context, id int64, from, to State, reason, reasonKey string) bool {
	n, err := e.h.Queries().SetStorageMoveState(ctx, store.SetStorageMoveStateParams{
		State: string(to), Reason: reason, ReasonKey: reasonKey, Now: e.now(), ID: id, FromState: string(from),
	})
	if err != nil {
		e.log().Error("storage move: change the state", "from", from, "to", to, "err", err)
		return false
	}
	return n == 1
}

func (e *Engine) audit(ctx context.Context, by int64, action audit.Action, details map[string]any) {
	ev := audit.Event{At: e.h.Now(), Action: action, Target: audit.Target{Kind: audit.TargetStorage}, Details: details}
	if by > 0 {
		ev.Actor = audit.Actor{ID: by}
	}
	e.h.Audit(ctx, ev)
}

// open returns the open move, ErrNoMove when there is none.
func (e *Engine) open(ctx context.Context) (store.StorageMove, error) {
	m, err := e.h.Queries().GetOpenStorageMove(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNoMove
	}
	return m, err
}

// current is the storage in use and where it is.
func (e *Engine) current(ctx context.Context) (storage.Storage, storage.Status, Location, error) {
	st, status := e.h.Holder().Current()
	loc := Location{Kind: status.Kind}
	if loc.Kind == "" {
		loc.Kind = storage.KindLocal
	}
	if loc.Kind == storage.KindS3 {
		l, err := readS3Location(ctx, e.h.Queries(), currentS3Settings)
		if err != nil {
			return st, status, loc, err
		}
		loc = l
	}
	return st, status, loc, nil
}

// Start opens a move to target: the API has checked it (CanStart, under its
// locks). keys are the target S3's (nil for a local target): they go to the
// vault, with the row, in one transaction.
func (e *Engine) Start(ctx context.Context, by int64, target Target, keys *S3Keys) (store.StorageMove, error) {
	e.actMu.Lock()
	defer e.actMu.Unlock()
	_, _, src, err := e.current(ctx)
	if err != nil {
		return store.StorageMove{}, err
	}
	dst := Location{Kind: target.Kind, Endpoint: target.Endpoint, Bucket: target.Bucket, Prefix: target.Prefix}
	if dst.Kind == storage.KindS3 {
		if keys == nil {
			return store.StorageMove{}, errors.New("storagemove: an S3 target needs its keys")
		}
		dst.Region, dst.PathStyle = keys.Region, keys.PathStyle
	}
	totals, err := e.h.Queries().StorageMoveTotals(ctx)
	if err != nil {
		return store.StorageMove{}, err
	}
	now := e.now()
	// ctx is the request's, maybe detached from it: a request whose session
	// ended opens no move (#352).
	if err := inflight.Cause(ctx); err != nil {
		return store.StorageMove{}, err
	}
	tx, err := e.h.DB().BeginTx(ctx, nil)
	if err != nil {
		return store.StorageMove{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if dst.Kind == storage.KindS3 {
		if err := e.h.Vault().PutTx(ctx, tx, storage.SecretS3TargetAccessKey, keys.AccessKey); err != nil {
			return store.StorageMove{}, fmt.Errorf("%w: %w", ErrVaultLocked, err)
		}
		if err := e.h.Vault().PutTx(ctx, tx, storage.SecretS3TargetSecretKey, keys.SecretKey); err != nil {
			return store.StorageMove{}, fmt.Errorf("%w: %w", ErrVaultLocked, err)
		}
	}
	startedBy := sql.NullInt64{Int64: by, Valid: by > 0}
	if _, err := e.h.Queries().WithTx(tx).InsertStorageMove(ctx, store.InsertStorageMoveParams{
		SourceKind: src.Kind, SourceJson: src.JSON(), TargetKind: dst.Kind, TargetJson: dst.JSON(),
		StartedBy: startedBy, StartedAt: now, UpdatedAt: now, TotalObjects: totals.Objects, TotalBytes: totals.Bytes,
	}); err != nil {
		return store.StorageMove{}, err
	}
	if err := tx.Commit(); err != nil {
		return store.StorageMove{}, err
	}
	// The journal's storage.move_started is the API's (one line per event):
	// the engine writes every other line of the move.
	e.mu.Lock()
	e.samples, e.sampleMove = nil, 0
	e.mu.Unlock()
	e.stop.Store(false)
	e.poke()
	return e.h.Queries().GetOpenStorageMove(ctx)
}

// act runs an admin action on the open move: from the states allowed, by a
// to the state Next gives.
func (e *Engine) act(ctx context.Context, by int64, a Action, allowed ...State) (store.StorageMove, error) {
	m, err := e.open(ctx)
	if err != nil {
		return m, err
	}
	from := State(m.State)
	to, ok := Next(from, a)
	if !ok || (len(allowed) > 0 && !contains(allowed, from)) {
		return m, ErrBadState
	}
	if !e.setState(ctx, m.ID, from, to, reasonFor(a), "") {
		return m, ErrBadState
	}
	return e.h.Queries().GetOpenStorageMove(ctx)
}

func reasonFor(a Action) string {
	if a == ActPause {
		return "admin"
	}
	return ""
}

func contains(s []State, v State) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// Pause stops the copy: the copies running finish their object.
func (e *Engine) Pause(ctx context.Context, by int64) (store.StorageMove, error) {
	e.actMu.Lock()
	defer e.actMu.Unlock()
	m, err := e.act(ctx, by, ActPause, Copying, CatchingUp)
	if err != nil {
		return m, err
	}
	e.stop.Store(true)
	e.audit(ctx, by, audit.StorageMovePaused, map[string]any{"reason": "admin"})
	return m, nil
}

// Resume starts the copy again with a full pass.
func (e *Engine) Resume(ctx context.Context, by int64) (store.StorageMove, error) {
	return e.again(ctx, by, ActResume)
}

// Retry starts a failed move again.
func (e *Engine) Retry(ctx context.Context, by int64) (store.StorageMove, error) {
	return e.again(ctx, by, ActRetry)
}

func (e *Engine) again(ctx context.Context, by int64, a Action) (store.StorageMove, error) {
	e.actMu.Lock()
	defer e.actMu.Unlock()
	m, err := e.open(ctx)
	if err != nil {
		return m, err
	}
	if _, ok := Next(State(m.State), a); !ok {
		return m, ErrBadState
	}
	if m.TargetKind == storage.KindS3 || m.SourceKind == storage.KindS3 {
		if e.h.Vault().Locked() {
			return m, ErrVaultLocked
		}
	}
	// The freezes given up count from 0 again, in the same write as the
	// state: the administrator asked for new tries (a restart just after
	// reads 0 too).
	to, _ := Next(State(m.State), a)
	n, err := e.h.Queries().SetStorageMoveStateAgain(ctx, store.SetStorageMoveStateAgainParams{
		State: string(to), Now: e.now(), ID: m.ID, FromState: m.State,
	})
	if err != nil {
		return m, err
	}
	if n != 1 {
		return m, ErrBadState
	}
	if m, err = e.h.Queries().GetOpenStorageMove(ctx); err != nil {
		return m, err
	}
	e.stop.Store(false)
	e.audit(ctx, by, audit.StorageMoveResumed, nil)
	e.poke()
	return m, nil
}

// Cancel stops the move and erases its copies from the target (the loop
// does it, once the copies running are over). actor is "admin" or "command".
func (e *Engine) Cancel(ctx context.Context, by int64, actor string) (store.StorageMove, error) {
	e.actMu.Lock()
	defer e.actMu.Unlock()
	m, err := e.act(ctx, by, ActCancel)
	if err != nil {
		return m, err
	}
	e.stop.Store(true)
	e.audit(ctx, by, audit.StorageMoveCancelled, map[string]any{"by": actor})
	e.poke()
	return m, nil
}

// Approve accepts the source problems: seen is the count the administrator
// saw (ErrProblemsChanged when more came since).
func (e *Engine) Approve(ctx context.Context, by int64, seen int64) (store.StorageMove, error) {
	e.actMu.Lock()
	defer e.actMu.Unlock()
	m, err := e.open(ctx)
	if err != nil {
		return m, err
	}
	if State(m.State) != AwaitingApproval {
		return m, ErrBadState
	}
	n, err := e.h.Queries().AcceptStorageMoveProblems(ctx, store.AcceptStorageMoveProblemsParams{
		Now: e.now(), ID: m.ID, Seen: seen,
	})
	if err != nil {
		return m, err
	}
	if n != 1 {
		return m, ErrProblemsChanged
	}
	m, err = e.act(ctx, by, ActApprove)
	if err != nil {
		return m, err
	}
	e.audit(ctx, by, audit.StorageMoveProblemsApproved, map[string]any{"problems": seen})
	e.stop.Store(false)
	e.poke()
	return m, nil
}

// Running tells whether a move is open before its switch.
func (e *Engine) Running() bool {
	m, err := e.h.Queries().GetOpenStorageMove(context.Background())
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	return err != nil || BeforeSwitch(State(m.State))
}

// Status is the last move with its rate, its time left and the old storage.
func (e *Engine) Status(ctx context.Context) (Status, error) {
	s := Status{SecondsLeft: -1, Writing: e.h.Holder().Writing()}
	m, err := e.h.Queries().GetLastStorageMove(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	s.Move, s.HasMove = m, true
	e.mu.Lock()
	samples := append([]Sample(nil), e.samples...)
	ours := e.sampleMove == m.ID
	e.mu.Unlock()
	if ours && BeforeSwitch(State(m.State)) {
		if rate, left, ok := ETA(samples, m.DoneBytes, m.TotalBytes, e.h.Now()); ok {
			s.BytesPerSec, s.SecondsLeft = rate, int64(left.Seconds())
		}
	}
	if st := State(m.State); st == Switched || st == OldDeleting {
		old, err := e.oldLocation(ctx)
		if err != nil {
			return s, err
		}
		c, err := e.h.Queries().CountStorageMoveKeys(ctx, m.ID)
		if err != nil {
			return s, err
		}
		o := &OldStatus{Location: old, Objects: c.Objects, Bytes: toInt64(c.Bytes)}
		if m.SwitchedAt.Valid {
			var reminded time.Time
			if m.RemindedAt.Valid {
				reminded = time.Unix(m.RemindedAt.Int64, 0)
			}
			o.Remind = RemindOld(st, time.Unix(m.SwitchedAt.Int64, 0), reminded, e.h.Now())
		}
		s.Old = o
	}
	return s, nil
}

// toInt64 reads a SQLite number that sqlc typed as any.
func toInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case float64:
		return int64(n)
	case []byte:
		i, _ := strconv.ParseInt(string(n), 10, 64)
		return i
	case string:
		i, _ := strconv.ParseInt(n, 10, 64)
		return i
	}
	return 0
}

// toString reads a SQLite text that sqlc typed as any.
func toString(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case []byte:
		return string(s)
	}
	return ""
}

// sample records the done bytes for the rate (ETA keeps the last minute).
func (e *Engine) sample(id, doneBytes int64) {
	now := e.h.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sampleMove != id {
		e.samples, e.sampleMove = nil, id
	}
	e.samples = append(e.samples, Sample{At: now, Bytes: doneBytes})
	cut := 0
	for cut < len(e.samples) && now.Sub(e.samples[cut].At) > 2*time.Minute {
		cut++
	}
	e.samples = e.samples[cut:]
}
