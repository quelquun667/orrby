// Package tasks is the core's task queue (v0.4, #228): long work a person
// asked for (conversions, #229), stored in the tasks table (migration
// 00028) and run by one worker (Queue.Work) at most ORRBY_HEAVY_JOBS at a
// time, each in a shared heavy-job slot. What the work is lives in a
// registered addon.TaskKind; the queue only schedules, tracks progress,
// cancels, retries and purges.
//
// Rules:
//   - a task runs once at a time: a start claims it with a conditional
//     UPDATE (queued to running), under the queue's lock;
//   - the same task (owner, kind, input, params) exists once while queued
//     or running (tasks_one_active): asking again returns the first;
//   - fairness: the next task goes to the account with the fewest tasks
//     running, then to the one that started a task the longest ago, and an
//     account holds at most MaxActivePerOwner tasks queued or running;
//   - a stop leaves running tasks as they are; the next Work puts them
//     back in the queue, and their kind cleans up before running again;
//   - a kind whose addon is removed, stopped or put in error is retired:
//     its waiting tasks fail with ErrorUnavailable, its running ones stop,
//     clean up and fail the same way; at Orrby's stop it is only suspended:
//     its tasks wait for the next start;
//   - finished tasks are kept Retention, then Purge removes them.
package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/scheduler"
)

const (
	// Retention is how long a finished task stays listed (owner's
	// decision, 2026-11-20: 7 days).
	Retention = 7 * 24 * time.Hour
	// MaxActivePerOwner bounds the tasks one account has queued or running:
	// one account cannot fill the queue for everyone.
	MaxActivePerOwner = 100
	// MaxParams bounds a task's options (JSON), as the table does.
	MaxParams = 4096
	// ListLimit bounds a list.
	ListLimit = 200
	// pollEvery: the worker looks at the queue at least this often, besides
	// the wake-ups of Enqueue, Retry, Register and a finished task.
	pollEvery = time.Minute
	// cleanupTimeout bounds a kind's Cleanup.
	cleanupTimeout = 2 * time.Minute
	// ErrorUnavailable is the error code of a task whose kind was retired.
	ErrorUnavailable = "unavailable"
	// ErrorCleanup is the error code of a task whose kind could not clean
	// up what a cut run left before running again: it does not run over
	// a partial output, and may be retried.
	ErrorCleanup = "cleanup"
)

// Errors of the queue.
var (
	// ErrNotFound: no such task, or the viewer may not see it (never told
	// apart).
	ErrNotFound = errors.New("tasks: not found")
	// ErrConflict: the task is not in a state that allows it (cancel a
	// finished task, retry one that did not fail, or the same task is
	// already queued again).
	ErrConflict = errors.New("tasks: the task's state does not allow it")
	// ErrTooMany: the account already has MaxActivePerOwner tasks queued
	// or running.
	ErrTooMany = errors.New("tasks: too many tasks queued or running for this account")
	// ErrUnknownKind: no kind of that name is registered.
	ErrUnknownKind = errors.New("tasks: unknown kind")
	// ErrBadRequest: invalid kind name or params.
	ErrBadRequest = errors.New("tasks: invalid request")
)

// Slots hands out the heavy-job slots (*scheduler.Slots).
type Slots interface {
	Acquire(ctx context.Context) (release func(), err error)
}

// Options configure a Queue.
type Options struct {
	DB     *sql.DB
	Logger *slog.Logger
	// Clock gives the time and the worker's poll timer (nil: the machine's).
	Clock scheduler.Clock
	// Limit is how many tasks run at once (ORRBY_HEAVY_JOBS, at least 1).
	Limit int
	// Slots are the heavy-job slots shared with previews and hashes; a task
	// holds one while it runs (nil: none, in tests).
	Slots Slots
}

// Queue is the task queue.
type Queue struct {
	q      *store.Queries
	logger *slog.Logger
	clock  scheduler.Clock
	limit  int
	slots  Slots
	wake   chan struct{}
	wg     sync.WaitGroup

	mu      sync.Mutex
	kinds   map[string]addon.TaskKind
	running map[int64]*run
	// retired holds the kinds retired and not registered again: a task of
	// one queued at the moment of its retirement fails at once.
	retired map[string]bool

	// beforeClaim, in tests only, runs between the look at the next task
	// and its claim, under mu.
	beforeClaim func(id int64)
}

// run is a task a worker runs now.
type run struct {
	kind   string
	cancel context.CancelCauseFunc
	// done is closed once the run is recorded.
	done chan struct{}
	// cancelled: a person cancelled it; finished: its Run returned;
	// retired: its kind was retired; suspended: its kind was suspended
	// (Orrby stops). All under Queue.mu.
	cancelled, finished, retired, suspended bool
	progress                                atomic.Uint64 // math.Float64bits
}

// ErrCancelledByPerson is the cause (context.Cause) of the context of a run
// that a person cancelled; a run cut by Orrby's stop, or by the retirement
// of its kind, has none of it.
var ErrCancelledByPerson = errors.New("tasks: cancelled by its owner")

// CancelledByPerson reports whether the context of a run ended because a
// person cancelled the task, rather than Orrby stopping.
func CancelledByPerson(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), ErrCancelledByPerson)
}

// Limit is how many tasks may run at once.
func (q *Queue) Limit() int { return q.limit }

// New returns a queue with no kind registered.
func New(o Options) *Queue {
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Clock == nil {
		o.Clock = scheduler.RealClock()
	}
	return &Queue{
		q: store.New(o.DB), logger: o.Logger, clock: o.Clock, limit: max(o.Limit, 1), slots: o.Slots,
		wake: make(chan struct{}, 1), kinds: map[string]addon.TaskKind{}, running: map[int64]*run{},
		retired: map[string]bool{},
	}
}

var kindName = regexp.MustCompile(`^[a-z][a-z0-9]*(\.[a-z0-9_-]+)+$`)

// Register adds a kind. Its queued tasks may run from now on.
func (q *Queue) Register(k addon.TaskKind) error {
	name := k.Kind()
	if len(name) > 64 || !kindName.MatchString(name) {
		return fmt.Errorf("%w: kind name %q", ErrBadRequest, name)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, ok := q.kinds[name]; ok {
		return fmt.Errorf("tasks: kind %q registered twice", name)
	}
	q.kinds[name] = k
	delete(q.retired, name)
	q.signal()
	return nil
}

// Suspend removes a kind while Orrby stops (its addon stops with it): its
// queued tasks wait for the next start, and its running ones are stopped
// and left running, so that the next Work queues them again (their kind
// cleans up first), as a stop of Orrby does. It waits for those runs until
// ctx ends.
func (q *Queue) Suspend(ctx context.Context, name string) error {
	return q.unregister(ctx, name, false)
}

// Retire removes a kind for good (its addon is removed, stopped or put in
// error): its queued tasks fail with ErrorUnavailable, and its running ones
// are stopped, cleaned up and fail the same way. It waits for those runs
// until ctx ends, so that the kind's Cleanup runs before its addon stops.
// A failed task may be retried once the kind is registered again.
func (q *Queue) Retire(ctx context.Context, name string) error {
	return q.unregister(ctx, name, true)
}

func (q *Queue) unregister(ctx context.Context, name string, retire bool) error {
	q.mu.Lock()
	delete(q.kinds, name)
	var waits []chan struct{}
	for _, r := range q.running {
		if r.kind != name || r.finished {
			continue
		}
		if retire {
			r.retired = true
		} else {
			r.suspended = true
		}
		r.cancel(nil)
		waits = append(waits, r.done)
	}
	var err error
	if retire {
		q.retired[name] = true
		err = q.failQueued(ctx, name)
	}
	q.mu.Unlock()
	for _, d := range waits {
		select {
		case <-d:
		case <-ctx.Done():
			// The kind's Run ignores its context: the task keeps its
			// heavy-job slot until Run returns, and nothing can take it back.
			q.logger.Error("tasks: a task did not stop when its kind was removed; its Run must respect ctx, the heavy-job slot stays taken until it returns",
				"kind", name, "retire", retire)
			return fmt.Errorf("tasks: the running tasks of %q did not stop: %w", name, ctx.Err())
		}
	}
	return err
}

// failQueued fails the queued tasks of a retired kind, under q.mu.
func (q *Queue) failQueued(ctx context.Context, name string) error {
	n, err := q.q.FailQueuedTasksOfKind(context.WithoutCancel(ctx), store.FailQueuedTasksOfKindParams{
		ErrorCode: sql.NullString{String: ErrorUnavailable, Valid: true},
		Now:       sql.NullInt64{Int64: q.nowMS(), Valid: true},
		Kind:      name,
	})
	if err != nil {
		return fmt.Errorf("tasks: fail the waiting tasks of %q: %w", name, err)
	}
	if n > 0 {
		q.logger.Info("tasks: waiting tasks of a retired kind failed", "kind", name, "tasks", n)
	}
	return nil
}

// Request asks for a task.
type Request struct {
	Owner       int64
	Kind        string
	InputNodeID string
	// Params are the kind's options (JSON; nil: {}).
	Params []byte
	// ByToken: asked by a request made with an API token of Owner. The run
	// then checks the rights as the token would, never as an
	// administrator (RunByTokenOf).
	ByToken bool
}

// Enqueue queues a task of a registered kind and returns it; the same
// task already queued or running is returned instead of a second one.
// The kind checks what the owner may do before calling it.
func (q *Queue) Enqueue(ctx context.Context, r Request) (store.Task, error) {
	params := string(r.Params)
	if params == "" {
		params = "{}"
	}
	if len(params) > MaxParams || !json.Valid([]byte(params)) {
		return store.Task{}, fmt.Errorf("%w: params", ErrBadRequest)
	}
	q.mu.Lock()
	_, known := q.kinds[r.Kind]
	q.mu.Unlock()
	if !known {
		return store.Task{}, fmt.Errorf("%w: %q", ErrUnknownKind, r.Kind)
	}
	input := sql.NullString{String: r.InputNodeID, Valid: r.InputNodeID != ""}
	// One statement checks the cap and inserts: requests at the same moment
	// never pass it. Nothing back: the same task is already queued or
	// running (it is returned), or the account is at its cap.
	t, err := q.q.InsertTask(ctx, store.InsertTaskParams{
		OwnerID: r.Owner, Kind: r.Kind, InputNodeID: input, Params: params, Now: q.nowMS(),
		MaxActive: MaxActivePerOwner, ByToken: flag(r.ByToken),
	})
	if errors.Is(err, sql.ErrNoRows) {
		t, err = q.q.FindActiveTask(ctx, store.FindActiveTaskParams{
			OwnerID: r.Owner, Kind: r.Kind, InputNodeID: input, Params: params,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return store.Task{}, ErrTooMany
		}
	}
	if err != nil {
		return store.Task{}, fmt.Errorf("queue a task: %w", err)
	}
	q.mu.Lock()
	gone := q.retired[r.Kind]
	if gone {
		// Retired between the check above and the insert: the task fails
		// like the others of its kind rather than wait for good.
		err = q.failQueued(ctx, r.Kind)
	}
	q.mu.Unlock()
	if gone {
		if err != nil {
			return store.Task{}, err
		}
		return store.Task{}, fmt.Errorf("%w: %q", ErrUnknownKind, r.Kind)
	}
	q.signal()
	return t, nil
}

// Get returns a task the viewer may see.
func (q *Queue) Get(ctx context.Context, v Viewer, id int64) (store.Task, error) {
	t, err := q.q.GetTask(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !Decide(v, t.OwnerID, t.State).See {
		return store.Task{}, ErrNotFound
	}
	if err != nil {
		return store.Task{}, fmt.Errorf("read task %d: %w", id, err)
	}
	return q.live(t), nil
}

// List returns the owner's tasks changed since since (Unix ms; 0: all)
// and those still queued or running, newest first, with the cursor of the
// next call.
func (q *Queue) List(ctx context.Context, owner, since int64) ([]store.Task, int64, error) {
	cursor := q.nowMS()
	ts, err := q.q.ListTasks(ctx, store.ListTasksParams{OwnerID: owner, Since: since, Lim: ListLimit})
	if err != nil {
		return nil, 0, fmt.Errorf("list the tasks of %d: %w", owner, err)
	}
	for i := range ts {
		ts[i] = q.live(ts[i])
	}
	return ts, cursor, nil
}

// live puts the progress of a running task in t.
func (q *Queue) live(t store.Task) store.Task {
	if t.State != StateRunning {
		return t
	}
	q.mu.Lock()
	r, ok := q.running[t.ID]
	q.mu.Unlock()
	if ok {
		t.Progress = math.Float64frombits(r.progress.Load())
	}
	return t
}

// Cancel cancels a queued or running task: its owner, or an
// administrator. A running task stops at its kind's next check of its
// context, which then cleans up what it wrote.
func (q *Queue) Cancel(ctx context.Context, v Viewer, id int64) error {
	t, err := q.q.GetTask(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("read task %d: %w", id, err)
	}
	if rt := Decide(v, t.OwnerID, t.State); !rt.Cancel {
		if rt.See {
			return ErrConflict
		}
		return ErrNotFound
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	n, err := q.q.CancelQueuedTask(ctx, store.CancelQueuedTaskParams{Now: sql.NullInt64{Int64: q.nowMS(), Valid: true}, ID: id})
	if err != nil {
		return fmt.Errorf("cancel task %d: %w", id, err)
	}
	if n == 1 {
		return nil
	}
	if r, ok := q.running[id]; ok && !r.finished {
		r.cancelled = true
		r.cancel(ErrCancelledByPerson)
		return nil
	}
	return ErrConflict
}

// Retry queues a failed task again: its owner only.
func (q *Queue) Retry(ctx context.Context, v Viewer, id int64) (store.Task, error) {
	t, err := q.q.GetTask(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Task{}, ErrNotFound
	}
	if err != nil {
		return store.Task{}, fmt.Errorf("read task %d: %w", id, err)
	}
	if rt := Decide(v, t.OwnerID, t.State); !rt.Retry {
		if rt.See {
			return store.Task{}, ErrConflict
		}
		return store.Task{}, ErrNotFound
	}
	q.mu.Lock()
	_, known := q.kinds[t.Kind]
	q.mu.Unlock()
	if !known {
		// Its addon is not running: queued again, it would wait for good.
		return store.Task{}, ErrConflict
	}
	// One statement checks the cap and queues the task again, as Enqueue.
	done, err := q.q.RetryTask(ctx, store.RetryTaskParams{
		Now: q.nowMS(), ID: id, OwnerID: t.OwnerID, MaxActive: MaxActivePerOwner, ByToken: flag(v.Token),
	})
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		// The same task was asked for again meanwhile and waits already.
		return store.Task{}, ErrConflict
	}
	if err != nil {
		return store.Task{}, fmt.Errorf("retry task %d: %w", id, err)
	}
	if done != 1 {
		return store.Task{}, q.whyNotRetried(ctx, id, t.OwnerID)
	}
	q.mu.Lock()
	gone := q.retired[t.Kind]
	if gone {
		// Retired between the check above and the update: the task fails
		// again like the others of its kind rather than wait for good.
		err = q.failQueued(ctx, t.Kind)
	}
	q.mu.Unlock()
	if gone {
		if err != nil {
			return store.Task{}, err
		}
		return store.Task{}, ErrConflict
	}
	q.signal()
	return q.Get(ctx, v, id)
}

// Room is how many more tasks owner may queue now (MaxActivePerOwner).
func (q *Queue) Room(ctx context.Context, owner int64) (int, error) {
	n, err := q.q.CountActiveTasks(ctx, owner)
	if err != nil {
		return 0, fmt.Errorf("count the tasks of %d: %w", owner, err)
	}
	return max(0, MaxActivePerOwner-int(n)), nil
}

// whyNotRetried tells why RetryTask changed nothing: the account is at its
// cap (ErrTooMany) or the task is no longer failed (ErrConflict).
func (q *Queue) whyNotRetried(ctx context.Context, id, owner int64) error {
	t, err := q.q.GetTask(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("read task %d: %w", id, err)
	}
	if t.State != StateFailed {
		return ErrConflict
	}
	n, err := q.q.CountActiveTasks(ctx, owner)
	if err != nil {
		return fmt.Errorf("count the tasks of %d: %w", owner, err)
	}
	if n >= MaxActivePerOwner {
		return ErrTooMany
	}
	return ErrConflict
}

// Purge removes the tasks finished more than Retention ago.
func (q *Queue) Purge(ctx context.Context) (int64, error) {
	before := q.clock.Now().Add(-Retention).UnixMilli()
	return q.q.PurgeTasks(ctx, sql.NullInt64{Int64: before, Valid: true})
}

// Work runs the queue until ctx ends, then waits for the tasks it started
// (their kinds see ctx end). It first puts back in the queue what a
// previous run left running. One Work at a time per database.
func (q *Queue) Work(ctx context.Context) {
	if n, err := q.q.ResetRunningTasks(ctx, q.nowMS()); err != nil {
		if ctx.Err() == nil {
			q.logger.Error("tasks: put back the tasks of the last run", "error", err.Error())
		}
	} else if n > 0 {
		q.logger.Info("tasks: tasks cut by the last stop queued again", "tasks", n)
	}
	defer q.wg.Wait()
	for ctx.Err() == nil {
		if q.startNext(ctx) {
			continue
		}
		t := q.clock.NewTimer(pollEvery)
		select {
		case <-ctx.Done():
		case <-q.wake:
		case <-t.C():
		}
		t.Stop()
	}
}

// signal wakes the worker (never blocks).
func (q *Queue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *Queue) nowMS() int64 { return q.clock.Now().UnixMilli() }

// kindNames returns the registered names, under q.mu.
func (q *Queue) kindNames() []string {
	names := make([]string, 0, len(q.kinds))
	for n := range q.kinds {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// startNext starts the next task when a run is free, and says whether it
// did.
func (q *Queue) startNext(ctx context.Context) bool {
	q.mu.Lock()
	full := len(q.running) >= q.limit
	kinds := q.kindNames()
	q.mu.Unlock()
	if full || len(kinds) == 0 {
		return false
	}
	// A look first, so that an empty queue takes no heavy slot.
	if _, err := q.q.NextTask(ctx, kinds); err != nil {
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			q.logger.Error("tasks: read the queue", "error", err.Error())
		}
		return false
	}
	release := func() {}
	if q.slots != nil {
		r, err := q.slots.Acquire(ctx)
		if err != nil {
			return false
		}
		release = r
	}
	q.mu.Lock()
	t, kind, r, rctx, ok := q.claim(ctx)
	q.mu.Unlock()
	if !ok {
		release()
		return false
	}
	q.wg.Add(1)
	go q.execute(ctx, rctx, kind, t, r, release)
	return true
}

// claim takes the next task and marks it running, under q.mu.
func (q *Queue) claim(ctx context.Context) (store.Task, addon.TaskKind, *run, context.Context, bool) {
	t, err := q.q.NextTask(ctx, q.kindNames())
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			q.logger.Error("tasks: read the queue", "error", err.Error())
		}
		return t, nil, nil, nil, false
	}
	if q.beforeClaim != nil {
		q.beforeClaim(t.ID)
	}
	n, err := q.q.ClaimTask(ctx, store.ClaimTaskParams{Now: sql.NullInt64{Int64: q.nowMS(), Valid: true}, ID: t.ID})
	if err != nil || n != 1 {
		if err != nil && ctx.Err() == nil {
			q.logger.Error("tasks: start a task", "task", t.ID, "error", err.Error())
		}
		return t, nil, nil, nil, false
	}
	t.State, t.Attempts, t.Progress = StateRunning, t.Attempts+1, 0
	rctx, cancel := context.WithCancelCause(ctx)
	r := &run{kind: t.Kind, cancel: cancel, done: make(chan struct{})}
	q.running[t.ID] = r
	return t, q.kinds[t.Kind], r, rctx, true
}

// execute runs one claimed task and writes how it ended.
func (q *Queue) execute(parent, rctx context.Context, kind addon.TaskKind, t store.Task, r *run, release func()) {
	defer q.wg.Done()
	task := addon.Task{
		ID: t.ID, Owner: addon.UserID(t.OwnerID), Kind: t.Kind, InputNodeID: t.InputNodeID.String,
		Params: []byte(t.Params), Attempt: int(t.Attempts),
	}
	log := q.logger.With("task", t.ID, "kind", t.Kind)
	bg := context.WithoutCancel(parent)
	if t.ByToken != 0 {
		rctx, bg = withTokenRun(rctx, t.OwnerID), withTokenRun(bg, t.OwnerID)
	}
	var (
		res      addon.TaskResult
		err      error
		cleanErr error
	)
	if t.Attempts > 1 {
		// A start after a cut one (or a retry): what it left goes first,
		// and the run waits for it to be gone (a partial output would stay
		// next to the new one).
		cleanErr = q.cleanup(bg, kind, task, log)
	}
	if cleanErr == nil {
		res, err = q.safeRun(rctx, kind, task, r, log)
	}
	q.mu.Lock()
	r.finished = true
	byPerson, retired, suspended := r.cancelled, r.retired, r.suspended
	q.mu.Unlock()
	r.cancel(nil)

	finish := store.FinishTaskParams{ID: t.ID, Now: sql.NullInt64{Int64: q.nowMS(), Valid: true}}
	switch {
	case byPerson && (cleanErr != nil || err != nil):
		// A run that succeeded although it was cancelled (its result was
		// being recorded) ends done below, with its result: it exists.
		_ = q.cleanup(bg, kind, task, log) // logged; the task ends as decided above
		finish.State, finish.Progress = StateCancelled, math.Float64frombits(r.progress.Load())
	case cleanErr != nil:
		log.Error("tasks: a task did not run, what its last run left could not be cleaned up", "error", cleanErr.Error())
		finish.State, finish.Progress = StateFailed, 0
		finish.ErrorCode = sql.NullString{String: ErrorCleanup, Valid: true}
	case err == nil:
		finish.State, finish.Progress = StateDone, 1
		finish.OutputNodeID = sql.NullString{String: res.OutputNodeID, Valid: res.OutputNodeID != ""}
	case retired:
		log.Warn("tasks: a task stopped, its kind was retired")
		_ = q.cleanup(bg, kind, task, log) // logged; the task ends as decided above
		finish.State, finish.Progress = StateFailed, math.Float64frombits(r.progress.Load())
		finish.ErrorCode = sql.NullString{String: ErrorUnavailable, Valid: true}
	case suspended, parent.Err() != nil:
		// Orrby stops: the task stays running, and the next Work queues it
		// again; its kind cleans up before that run.
		finish.State = ""
	default:
		code := addon.TaskErrorCode(err)
		log.Warn("tasks: a task failed", "code", code, "error", err.Error())
		_ = q.cleanup(bg, kind, task, log) // logged; the task ends as decided above
		finish.State, finish.Progress = StateFailed, math.Float64frombits(r.progress.Load())
		finish.ErrorCode = sql.NullString{String: code, Valid: true}
	}
	if finish.State != "" {
		finish.Now = sql.NullInt64{Int64: q.nowMS(), Valid: true}
		if _, err := q.q.FinishTask(bg, finish); err != nil {
			log.Error("tasks: record the end of a task", "state", finish.State, "error", err.Error())
		}
	}
	q.mu.Lock()
	delete(q.running, t.ID)
	q.mu.Unlock()
	close(r.done)
	release()
	q.signal()
}

// safeRun calls the kind's Run; a panic is a failure.
func (q *Queue) safeRun(ctx context.Context, kind addon.TaskKind, t addon.Task, r *run, log *slog.Logger) (res addon.TaskResult, err error) {
	defer func() {
		if p := recover(); p != nil {
			log.Error("tasks: a task panicked", "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			err = &addon.TaskError{Code: "internal", Err: fmt.Errorf("panic: %v", p)}
		}
	}()
	return kind.Run(ctx, t, func(p float64) {
		if math.IsNaN(p) {
			return
		}
		r.progress.Store(math.Float64bits(min(max(p, 0), 1)))
	})
}

// cleanup calls the kind's Cleanup, bounded in time; a panic or an error
// is logged and returned.
func (q *Queue) cleanup(ctx context.Context, kind addon.TaskKind, t addon.Task, log *slog.Logger) (err error) {
	ctx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			log.Error("tasks: a cleanup panicked", "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			err = fmt.Errorf("cleanup panicked: %v", p)
		}
	}()
	if err := kind.Cleanup(ctx, t); err != nil {
		log.Error("tasks: clean up after a task", "error", err.Error())
		return err
	}
	return nil
}

// flag is a boolean as SQLite keeps it.
func flag(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

type tokenRunKey struct{}

// withTokenRun marks ctx as the run of a task that a request made with an
// API token of owner asked for (tasks.by_token, migration 00033).
func withTokenRun(ctx context.Context, owner int64) context.Context {
	return context.WithValue(ctx, tokenRunKey{}, owner)
}

// RunByTokenOf reports whether ctx is the run (or the cleanup) of a task
// asked for with an API token of the account id. A token is never an
// administrator (owner's decision, 2026-11-25): api.RequestPerson reads it
// so that the run, days after the request, checks the rights again
// without the source `admin` of the effective access.
func RunByTokenOf(ctx context.Context, id int64) bool {
	owner, ok := ctx.Value(tokenRunKey{}).(int64)
	return ok && owner == id
}
