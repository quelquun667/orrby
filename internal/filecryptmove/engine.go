package filecryptmove

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/filecrypt"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// Host is what the engine needs from the server (the API provides it).
type Host interface {
	Queries() *store.Queries
	InTx(ctx context.Context, fn func(q *store.Queries) error) error
	Holder() *storage.Holder
	Crypt() *storage.Crypt
	BackupRunning() bool                       // a server backup is being written
	Audit(ctx context.Context, ev audit.Event) // in its own transaction
	Logger() *slog.Logger
	// Vault holds files.key.<id>: removed at the end of a pass towards off.
	Vault() *secrets.Store
	// HeavySlot is the server's heavy-task slot, as storagemove.Host.
	HeavySlot(ctx context.Context) (release func(), err error)
	// Now is the clock (a simulated one in the tests).
	Now() time.Time
}

// The errors of the engine's actions; the API words them. A refusal of
// filecrypt.Next comes back as a filecrypt.Refusal.
var (
	// ErrNoRawStorage: the managed storage is not an S3 bucket.
	ErrNoRawStorage = errors.New("filecryptmove: the managed storage is not an S3 bucket")
	// ErrProblemsChanged: more problems came since the administrator saw them.
	ErrProblemsChanged = errors.New("filecryptmove: the problems changed since they were seen")
	// ErrStateChanged: the row changed under the action (another action won).
	ErrStateChanged = errors.New("filecryptmove: the state changed meanwhile")
	// ErrBadDirection: Start goes to encrypting or decrypting only.
	ErrBadDirection = errors.New("filecryptmove: a pass goes to encrypting or decrypting")
)

// Engine runs the pass. One loop (Run) does all of its work; the actions
// (Start, Pause, Resume, Retry, Approve, Disable, Boot) take actMu, one at
// a time, change the row, and wake the loop.
type Engine struct {
	h    Host
	t    Tuning
	wake chan struct{}

	actMu sync.Mutex  // one admin action at a time
	stop  atomic.Bool // a pause asked: no new object starts
	objs  objects     // the objects in progress, abandoned ones included

	mu       sync.Mutex
	cancel   context.CancelFunc // the running round's
	approved map[int64]int64    // pass id -> problems approved (in memory: asked again after a restart)
	// The bucket's guards of the pass guardsPass (guardsOf).
	guards     storage.BucketGuards
	guardsPass int64
	guardsSet  bool

	clean atomic.Bool // the cleanup of temporaries is due
	// pauseFailed: an auto-pause set stop but did not pause the row (S1).
	pauseFailed atomic.Bool
	bootFreeze  atomic.Bool // the boot's freeze is due
	bucket      *bucket
	sleep       func(ctx context.Context, d time.Duration) error

	// For the tests: at is called at each step of an object (key) and of
	// the end (key ""); true stops the object there, as a crash would.
	at            func(step, key string) bool
	finishFreezes atomic.Int64 // freezes tried at the end of a pass
}

// New returns the engine; Run starts its loop, Boot resumes an open pass.
func New(h Host, t Tuning) *Engine {
	e := &Engine{h: h, t: t, wake: make(chan struct{}, 1), approved: map[int64]int64{}, sleep: sleepCtx}
	e.bucket = newBucket(t.PassMaxBytesPerSecond, h.Now, func(ctx context.Context, d time.Duration) error {
		return e.sleep(ctx, d)
	})
	return e
}

func (e *Engine) poke() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *Engine) now() int64 { return e.h.Now().Unix() }

func (e *Engine) log() *slog.Logger { return e.h.Logger() }

func inPass(s filecrypt.State) bool {
	return s == filecrypt.StateEncrypting || s == filecrypt.StateDecrypting
}

func direction(s filecrypt.State) string {
	if s == filecrypt.StateDecrypting {
		return "decrypt"
	}
	return "encrypt"
}

func status(row store.FilesCrypt) filecrypt.Status {
	return filecrypt.Status{
		State:      filecrypt.State(row.State),
		Paused:     row.Paused != 0,
		Reason:     filecrypt.PauseReason(row.PauseReason),
		KeyPending: row.KeyID != "",
		KeyShown:   row.RecoveryShownAt.Valid,
	}
}

func (e *Engine) audit(ctx context.Context, action audit.Action, details map[string]any) {
	e.h.Audit(ctx, audit.Event{At: e.h.Now(), Action: action,
		Target: audit.Target{Kind: audit.TargetStorage}, Details: details})
}

// raw is the managed storage's raw view; nil when it is not an S3 bucket.
func (e *Engine) raw() storage.RawObjects {
	cur, _ := e.h.Holder().Current()
	p, ok := cur.(storage.RawProvider)
	if !ok {
		return nil
	}
	return p.RawObjects()
}

// Run is the loop: it waits for work, and does it.
func (e *Engine) Run(ctx context.Context) {
	for ctx.Err() == nil {
		next := e.step(ctx)
		if next <= 0 {
			next = e.t.LoopIdle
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

// step does the pass's work until it has to wait; it returns when to look
// again (0: at the next wake or after LoopIdle).
func (e *Engine) step(ctx context.Context) time.Duration {
	row, err := e.h.Queries().GetFilesCrypt(ctx)
	if err != nil {
		if ctx.Err() == nil {
			e.log().Error("files encryption: read the state", "err", err)
		}
		return time.Minute
	}
	st := filecrypt.State(row.State)
	raw := e.raw()
	if raw == nil {
		if inPass(st) {
			e.log().Warn("files encryption: the managed storage is not an S3 bucket; the pass waits")
		}
		return 0
	}
	if e.clean.Load() {
		if err := e.cleanup(ctx, raw, row); err != nil {
			if ctx.Err() == nil {
				e.log().Warn("files encryption: clean the temporaries", "err", err)
			}
			return e.t.FinishFreezeRetry
		}
		e.clean.Store(false)
	}
	if !inPass(st) {
		return 0
	}
	if row.Paused == 0 && e.stop.Load() && e.pauseFailed.Load() && !e.objs.busy() && e.actMu.TryLock() {
		// stop without a paused row after an auto-pause whose read or
		// write failed (S1). No action runs (actMu) and no object is in
		// progress (none still inside autoPause): the loop goes on, and
		// pauses again if the reason still holds.
		if cur, err := e.h.Queries().GetFilesCrypt(ctx); err == nil && cur.Paused == 0 && cur.PassID == row.PassID {
			e.pauseFailed.Store(false)
			e.stop.Store(false)
		}
		e.actMu.Unlock()
	}
	ring := e.h.Crypt().Ring()
	if row.Paused != 0 {
		if filecrypt.PauseReason(row.PauseReason) != filecrypt.PauseKeyLocked || !ringHas(ring, row.KeyID) {
			return 0
		}
		// The key is back (Crypt.Load succeeded): key_locked resumes alone.
		if n, err := e.h.Queries().ResumeFilesCrypt(ctx); err != nil || n != 1 {
			return 0
		}
		e.audit(ctx, audit.StorageFilesCryptResumed, map[string]any{"direction": direction(st), "by": "boot"})
		e.log().Info("files encryption: the pass resumed", "direction", direction(st), "by", "boot",
			"objects", row.ObjectsDone, "objectsTotal", row.ObjectsTotal, "keyId", row.KeyID)
		e.stop.Store(false)
		e.clean.Store(true)
		return e.step(ctx)
	}
	if !ringHas(ring, row.KeyID) {
		e.autoPause(ctx, filecrypt.PauseKeyLocked)
		return 0
	}
	if e.bootFreeze.Load() {
		thaw, err := e.h.Holder().Freeze(ctx, e.t.FreezeWait)
		if err != nil {
			return e.t.FinishFreezeRetry
		}
		e.h.Crypt().SetState(st)
		thaw()
		e.bootFreeze.Store(false)
	}
	for {
		if e.stop.Load() {
			return 0
		}
		n, err := e.round(ctx, raw)
		if err != nil {
			if !errors.Is(err, errStopped) && ctx.Err() == nil {
				e.log().Warn("files encryption: a round of the pass", "err", err)
				return e.t.FinishFreezeRetry
			}
			return 0
		}
		if n == 0 {
			break
		}
	}
	return e.finish(ctx, raw, row)
}

// ringHas: the ring is open and its current key is id.
func ringHas(ring *filecrypt.Keyring, id string) bool {
	if ring == nil {
		return false
	}
	cur, ok := ring.Current()
	return ok && cur == id
}

// autoPause pauses the pass on its own (service_down, key_locked,
// problems); no new object starts.
func (e *Engine) autoPause(ctx context.Context, reason filecrypt.PauseReason) {
	e.pauseFailed.Store(true) // until the row is paused
	e.stop.Store(true)
	row, err := e.h.Queries().GetFilesCrypt(ctx)
	if err != nil {
		return
	}
	if _, err := filecrypt.Next(status(row), filecrypt.Event{Kind: filecrypt.EvAutoPause, Reason: reason}); err != nil {
		return
	}
	if n, err := e.h.Queries().PauseFilesCrypt(ctx, string(reason)); err != nil || n != 1 {
		return
	}
	e.pauseFailed.Store(false)
	e.log().Warn("files encryption: the pass paused", "reason", string(reason))
	e.audit(ctx, audit.StorageFilesCryptPaused, map[string]any{"direction": direction(filecrypt.State(row.State)), "reason": string(reason)})
}

// cancelRound abandons the objects in progress (their temporaries are
// removed) and stops the round.
func (e *Engine) cancelRound() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cancel != nil {
		e.cancel()
	}
}

// objects counts the objects in progress; wait returns when there are none.
type objects struct {
	mu   sync.Mutex
	n    int
	idle chan struct{}
}

func (o *objects) add() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.n == 0 {
		o.idle = make(chan struct{})
	}
	o.n++
}

// busy: an object is in progress.
func (o *objects) busy() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.n > 0
}

func (o *objects) done() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.n--
	if o.n == 0 {
		close(o.idle)
	}
}

// waitObjects returns when no object is in progress, or when ctx ends.
func (e *Engine) waitObjects(ctx context.Context) error {
	e.objs.mu.Lock()
	if e.objs.n == 0 {
		e.objs.mu.Unlock()
		return nil
	}
	idle := e.objs.idle
	e.objs.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Start begins a pass towards to: encrypting (activate, or Next 9b from a
// decrypting pass paused on problems) or decrypting (disable, Next 9a).
// The route has checked the request (keyStored, the warnings, a move or a
// restore); acceptPlain is the request's acceptPlainCopies. Under the
// freeze (StartFreezeWait): the row, then Crypt.SetState, then the gate
// opens. With nothing to handle, the pass ends in the same transaction.
// Without facts, the start's line says the versioning is unknown and
// counts no warning: the route calls StartWith.
func (e *Engine) Start(ctx context.Context, to filecrypt.State, acceptPlain bool) error {
	return e.StartWith(ctx, to, acceptPlain, StartFacts{})
}

// StartFacts are what the route read before a start towards encrypting,
// for the journal's storage.files_encryption_started line (contract "Le
// journal"): the bucket's versioning (empty: unknown) and the number of
// warnings the administrator accepted. The engine writes that line itself.
type StartFacts struct {
	Versioning filecrypt.Versioning
	Warnings   int
}

// StartWith is Start, with the facts of the start's line.
func (e *Engine) StartWith(ctx context.Context, to filecrypt.State, acceptPlain bool, facts StartFacts) error {
	e.actMu.Lock()
	defer e.actMu.Unlock()
	kind := filecrypt.EvStart
	switch to {
	case filecrypt.StateEncrypting:
	case filecrypt.StateDecrypting:
		kind = filecrypt.EvDisable
	default:
		return ErrBadDirection
	}
	q := e.h.Queries()
	row, err := q.GetFilesCrypt(ctx)
	if err != nil {
		return err
	}
	from := filecrypt.State(row.State)
	next, err := filecrypt.Next(status(row), filecrypt.Event{Kind: kind, Stored: true, AcceptPlain: acceptPlain})
	if err != nil {
		return err
	}
	if next.State != to {
		return ErrBadDirection
	}
	if to == filecrypt.StateEncrypting && !ringHas(e.h.Crypt().Ring(), row.KeyID) {
		return filecrypt.ErrKeyLocked
	}
	if e.raw() == nil {
		return ErrNoRawStorage
	}
	thaw, err := e.h.Holder().Freeze(ctx, e.t.StartFreezeWait)
	if err != nil {
		return err
	}
	defer thaw()
	tot, err := q.StorageMoveTotals(ctx)
	if err != nil {
		return err
	}
	final := to
	if tot.Objects == 0 {
		final = filecrypt.StateOn
		if to == filecrypt.StateDecrypting {
			final = filecrypt.StateOff
		}
	}
	now := e.now()
	err = e.h.InTx(ctx, func(q *store.Queries) error {
		n, err := q.StartFilesCryptPass(ctx, store.StartFilesCryptPassParams{To: string(to), Now: now, From: string(from)})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrStateChanged
		}
		if final == to {
			return q.SetFilesCryptTotals(ctx, store.SetFilesCryptTotalsParams{ObjectsTotal: tot.Objects, BytesTotal: tot.Bytes})
		}
		r, err := q.GetFilesCrypt(ctx)
		if err != nil {
			return err
		}
		n, err = q.FinishFilesCryptPass(ctx, store.FinishFilesCryptPassParams{To: string(final), Now: now, From: string(to), PassID: r.PassID})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrStateChanged
		}
		return nil
	})
	if err != nil {
		return err
	}
	e.h.Crypt().SetState(final)
	if final == filecrypt.StateOn {
		e.abortStale(ctx)
	}
	thaw()
	started := audit.StorageFilesEncryptionStarted
	if to == filecrypt.StateDecrypting {
		started = audit.StorageFilesDecryptionStarted
	}
	line := map[string]any{"objects": tot.Objects, "bytes": tot.Bytes}
	if to == filecrypt.StateEncrypting {
		v := facts.Versioning
		if v == "" {
			v = filecrypt.VersioningUnknown
		}
		line["versioning"], line["warnings"] = string(v), facts.Warnings
	}
	e.audit(ctx, started, line)
	e.log().Info("files encryption: the pass started", "direction", direction(to), "objects", tot.Objects,
		"bytes", tot.Bytes, "keyId", row.KeyID)
	if final != to {
		e.finished(ctx, to, store.FilesCrypt{KeyID: row.KeyID}, 0)
		return nil
	}
	e.stop.Store(false)
	e.clean.Store(true)
	e.poke()
	return nil
}

// Disable begins the pass that decrypts (Start towards decrypting).
func (e *Engine) Disable(ctx context.Context) error {
	return e.Start(ctx, filecrypt.StateDecrypting, false)
}

// Pause pauses the pass (admin): no new object starts, the objects in
// progress are abandoned (their temporaries removed). It returns once they
// are, or when ctx ends: the row is paused either way.
func (e *Engine) Pause(ctx context.Context) error {
	e.actMu.Lock()
	defer e.actMu.Unlock()
	row, err := e.h.Queries().GetFilesCrypt(ctx)
	if err != nil {
		return err
	}
	if _, err := filecrypt.Next(status(row), filecrypt.Event{Kind: filecrypt.EvPause}); err != nil {
		return err
	}
	n, err := e.h.Queries().PauseFilesCrypt(ctx, string(filecrypt.PauseAdmin))
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrStateChanged
	}
	e.stop.Store(true)
	e.cancelRound()
	e.audit(ctx, audit.StorageFilesCryptPaused, map[string]any{"direction": direction(filecrypt.State(row.State)), "reason": string(filecrypt.PauseAdmin)})
	e.log().Info("files encryption: the pass paused", "direction", direction(filecrypt.State(row.State)), "reason", string(filecrypt.PauseAdmin),
		"objects", row.ObjectsDone, "objectsTotal", row.ObjectsTotal)
	_ = e.waitObjects(ctx)
	return nil
}

// Resume resumes a paused pass. It first waits for the objects still in
// progress (abandoned by the pause): two PutTemp of one key never run at
// once (B-B5). ctx ending first changes nothing.
func (e *Engine) Resume(ctx context.Context) error {
	e.actMu.Lock()
	defer e.actMu.Unlock()
	q := e.h.Queries()
	row, err := q.GetFilesCrypt(ctx)
	if err != nil {
		return err
	}
	blocking, err := q.CountFilesCryptBlocking(ctx, row.PassID)
	if err != nil {
		return err
	}
	if _, err := filecrypt.Next(status(row), filecrypt.Event{Kind: filecrypt.EvResume, Blocking: blocking}); err != nil {
		return err
	}
	if err := e.waitObjects(ctx); err != nil {
		return err
	}
	if n, err := q.ResumeFilesCrypt(ctx); err != nil || n != 1 {
		return errors.Join(err, ErrStateChanged)
	}
	e.audit(ctx, audit.StorageFilesCryptResumed, map[string]any{"direction": direction(filecrypt.State(row.State)), "by": "admin"})
	e.log().Info("files encryption: the pass resumed", "direction", direction(filecrypt.State(row.State)), "by", "admin",
		"objects", row.ObjectsDone, "objectsTotal", row.ObjectsTotal)
	e.restartPass()
	return nil
}

// restartPass lets the loop run the pass again, after the cleanup.
func (e *Engine) restartPass() {
	e.forgetGuards()
	e.stop.Store(false)
	e.clean.Store(true)
	e.poke()
}

// Retry forgets the blocking problems (mismatch, read_failed) and resumes
// a pass paused on problems: those objects are tried again.
func (e *Engine) Retry(ctx context.Context) error {
	e.actMu.Lock()
	defer e.actMu.Unlock()
	row, err := e.h.Queries().GetFilesCrypt(ctx)
	if err != nil {
		return err
	}
	if _, err := filecrypt.Next(status(row), filecrypt.Event{Kind: filecrypt.EvRetry}); err != nil {
		return err
	}
	if err := e.waitObjects(ctx); err != nil {
		return err
	}
	err = e.h.InTx(ctx, func(q *store.Queries) error {
		n, err := q.DeleteFilesCryptProblemsOfKinds(ctx, row.PassID)
		if err != nil {
			return err
		}
		if err := q.DecFilesCryptProblems(ctx, n); err != nil {
			return err
		}
		if n, err := q.ResumeFilesCrypt(ctx); err != nil || n != 1 {
			return errors.Join(err, ErrStateChanged)
		}
		return nil
	})
	if err != nil {
		return err
	}
	e.audit(ctx, audit.StorageFilesCryptResumed, map[string]any{"direction": direction(filecrypt.State(row.State)), "by": "admin"})
	e.log().Info("files encryption: the pass resumed", "direction", direction(filecrypt.State(row.State)), "by", "admin",
		"objects", row.ObjectsDone, "objectsTotal", row.ObjectsTotal)
	e.restartPass()
	return nil
}

// unapprovedKinds are the problems that ask the administrator's approval
// before a decrypting pass ends (Next 19).
var unapprovedKinds = map[string]bool{
	string(filecrypt.ProblemDamaged):       true,
	string(filecrypt.ProblemUnknownKey):    true,
	string(filecrypt.ProblemForeignHeader): true,
}

// unapproved counts the problems of the pass that ask an approval, less
// those already approved.
func (e *Engine) unapproved(ctx context.Context, q *store.Queries, passID int64) (all, left int64, err error) {
	after := ""
	for {
		page, err := q.ListFilesCryptProblems(ctx, store.ListFilesCryptProblemsParams{PassID: passID, After: after, Limit: 500})
		if err != nil {
			return 0, 0, err
		}
		for _, p := range page {
			if unapprovedKinds[p.Kind] {
				all++
			}
			after = p.ObjectKey
		}
		if len(page) < 500 {
			break
		}
	}
	e.mu.Lock()
	left = max(all-e.approved[passID], 0)
	e.mu.Unlock()
	return all, left, nil
}

// Approve accepts the problems of a decrypting pass paused on problems
// (damaged, unknown_key, foreign_header): problems is the count the
// administrator saw, every kind included as GET .../encryption shows it
// (ErrProblemsChanged when it changed). The approval is
// kept in memory: after a restart the end asks for it again.
func (e *Engine) Approve(ctx context.Context, problems int64) error {
	e.actMu.Lock()
	defer e.actMu.Unlock()
	q := e.h.Queries()
	row, err := q.GetFilesCrypt(ctx)
	if err != nil {
		return err
	}
	if _, err := filecrypt.Next(status(row), filecrypt.Event{Kind: filecrypt.EvApprove}); err != nil {
		return err
	}
	all, _, err := e.unapproved(ctx, q, row.PassID)
	if err != nil {
		return err
	}
	// The screen shows the row's count, every kind included (a missing key
	// too): the administrator approves what it saw, all only is kept.
	if row.ProblemsCount != problems {
		return ErrProblemsChanged
	}
	if err := e.waitObjects(ctx); err != nil {
		return err
	}
	blocking, err := q.CountFilesCryptBlocking(ctx, row.PassID)
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.approved[row.PassID] = all
	e.mu.Unlock()
	e.audit(ctx, audit.StorageFilesCryptProblemsApproved, map[string]any{"problems": problems})
	if blocking == 0 {
		if n, err := q.ResumeFilesCrypt(ctx); err != nil || n != 1 {
			return errors.Join(err, ErrStateChanged)
		}
		e.restartPass()
	}
	return nil
}

// Boot resumes after a restart: Crypt.Load has set the state read in the
// database. The cleanup (the promotions cut by the stop, every temporary)
// runs paused or not; an open pass not paused takes the freeze again, then
// goes on.
func (e *Engine) Boot(ctx context.Context) {
	e.actMu.Lock()
	defer e.actMu.Unlock()
	q := e.h.Queries()
	row, err := q.GetFilesCrypt(ctx)
	if err != nil {
		e.bootFailed(ctx, "files encryption: read the state at boot", err)
		return
	}
	lines, err := q.ListFilesCryptInflight(ctx)
	if err != nil {
		e.bootFailed(ctx, "files encryption: read the promotions at boot", err)
		return
	}
	st := filecrypt.State(row.State)
	if st == filecrypt.StateOff {
		e.dropLeftKeys(ctx, row)
	}
	if inPass(st) {
		// A pass was open when the server stopped: it goes on from the
		// objects it noted, after the cleanup.
		e.log().Info("files encryption: a pass is open at the start", "direction", direction(st), "paused", row.Paused != 0,
			"reason", row.PauseReason, "objects", row.ObjectsDone, "objectsTotal", row.ObjectsTotal,
			"promotionsOpen", len(lines), "keyId", row.KeyID)
	}
	if inPass(st) || len(lines) > 0 {
		e.clean.Store(true)
	}
	if inPass(st) && row.Paused == 0 {
		e.bootFreeze.Store(true)
	}
	e.poke()
}

// dropLeftKeys removes, in state off, the files keys a pass towards off
// left in the vault (a stop between the end written and the key removed):
// those put before the end of the last pass, row.FinishedAt (none when no
// pass ever ended: NULL reads 0). The key of
// row.KeyID stays (off with a key id: a key made for an activation not
// started yet, whose recovery key may be out), and so does a key put
// after that end (made by a request while the server starts).
func (e *Engine) dropLeftKeys(ctx context.Context, row store.FilesCrypt) {
	const prefix = "files.key."
	left, err := e.h.Vault().List(ctx, prefix)
	if err != nil {
		e.bootFailed(ctx, "files encryption: list the files keys at boot", err)
		return
	}
	for _, s := range left {
		id := strings.TrimPrefix(s.Name, prefix)
		if (row.KeyID != "" && id == row.KeyID) || s.UpdatedAt.Unix() > row.FinishedAt.Int64 {
			continue
		}
		if err := e.h.Vault().Delete(ctx, s.Name); err != nil && !errors.Is(err, secrets.ErrNotFound) {
			e.bootFailed(ctx, "files encryption: remove a files key left at boot", err)
			continue
		}
		e.log().Info("files encryption: removed a files key left by the pass towards off", "keyId", id)
	}
}

// bootFailed logs an error of Boot, unless ctx has ended: the server is
// stopping, which is not a failure, and the next start boots again.
func (e *Engine) bootFailed(ctx context.Context, msg string, err error) {
	if ctx.Err() != nil {
		e.log().Info(msg+": the server is stopping", "err", err)
		return
	}
	e.log().Error(msg, "err", err)
}

// Running tells whether a pass is open (paused or not).
func (e *Engine) Running() bool { return inPass(e.h.Crypt().State()) }

// abortStale interrupts every unfinished multipart upload of the bucket:
// at the end towards on, those that left in the clear before the start
// (A-F-f).
func (e *Engine) abortStale(ctx context.Context) {
	cur, _ := e.h.Holder().Current()
	a, ok := cur.(interface {
		AbortStale(ctx context.Context, olderThan time.Duration) (int, error)
	})
	if !ok {
		return
	}
	if _, err := a.AbortStale(ctx, 0); err != nil {
		e.log().Warn("files encryption: abort the unfinished uploads", "err", err)
	}
}
