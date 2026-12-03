package tasks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
)

// The accounts of the tests.
const (
	alex  int64 = 1
	sam   int64 = 2
	admin int64 = 3
)

// fakeKind is a kind for the tests only: each run reports 0.5, tells the
// test it started, then waits for the test's verdict or for its context.
type fakeKind struct {
	name    string
	started chan addon.Task

	mu       sync.Mutex
	verdicts map[int64]chan verdict
	cleanups map[int64]int

	running, maxRunning atomic.Int32
	runs                sync.Map // task id -> *atomic.Int32
	// failCleanup makes Cleanup fail.
	failCleanup atomic.Bool
}

type verdict struct {
	out   string
	err   error
	panic bool
}

func newFakeKind(name string) *fakeKind {
	return &fakeKind{name: name, started: make(chan addon.Task, 100),
		verdicts: map[int64]chan verdict{}, cleanups: map[int64]int{}}
}

func (k *fakeKind) Kind() string { return k.name }

func (k *fakeKind) verdict(id int64) chan verdict {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.verdicts[id] == nil {
		k.verdicts[id] = make(chan verdict, 1)
	}
	return k.verdicts[id]
}

func (k *fakeKind) Run(ctx context.Context, t addon.Task, progress func(float64)) (addon.TaskResult, error) {
	n := k.running.Add(1)
	defer k.running.Add(-1)
	for {
		m := k.maxRunning.Load()
		if n <= m || k.maxRunning.CompareAndSwap(m, n) {
			break
		}
	}
	c, _ := k.runs.LoadOrStore(t.ID, new(atomic.Int32))
	c.(*atomic.Int32).Add(1)
	progress(0.5)
	k.started <- t
	select {
	case v := <-k.verdict(t.ID):
		if v.panic {
			panic("boom")
		}
		return addon.TaskResult{OutputNodeID: v.out}, v.err
	case <-ctx.Done():
		return addon.TaskResult{}, ctx.Err()
	}
}

func (k *fakeKind) Cleanup(_ context.Context, t addon.Task) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.cleanups[t.ID]++
	if k.failCleanup.Load() {
		return errors.New("cleanup failed")
	}
	return nil
}

func (k *fakeKind) cleaned(id int64) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.cleanups[id]
}

func (k *fakeKind) waitStart(t *testing.T) addon.Task {
	t.Helper()
	select {
	case s := <-k.started:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("no task started")
		return addon.Task{}
	}
}

// noStart checks that no task starts (the worker has gone back to sleep:
// its poll timer is armed).
func (k *fakeKind) noStart(t *testing.T, clock *schedtest.Clock) {
	t.Helper()
	clock.WaitTimers(t, 1)
	select {
	case s := <-k.started:
		t.Fatalf("task %d started", s.ID)
	default:
	}
}

type env struct {
	db    *sql.DB
	q     *Queue
	clock *schedtest.Clock
	kind  *fakeKind
	stop  func()
}

func newEnv(t *testing.T, limit int) *env {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := db.Migrate(ctx, d, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO users (id, username, is_admin) VALUES (1, 'alex', 0), (2, 'sam', 0), (3, 'root', 1)`); err != nil {
		t.Fatal(err)
	}
	e := &env{db: d, clock: schedtest.NewClock(), kind: newFakeKind("test.fake")}
	e.q = New(Options{DB: d, Clock: e.clock, Limit: limit})
	if err := e.q.Register(e.kind); err != nil {
		t.Fatal(err)
	}
	return e
}

// work starts the worker; stop ends it and waits.
func (e *env) work(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.q.Work(ctx); close(done) }()
	e.stop = func() { cancel(); <-done }
	t.Cleanup(e.stop)
}

func (e *env) enqueue(t *testing.T, owner int64, input string) int64 {
	t.Helper()
	task, err := e.q.Enqueue(context.Background(), Request{Owner: owner, Kind: "test.fake", InputNodeID: input})
	if err != nil {
		t.Fatal(err)
	}
	return task.ID
}

func (e *env) task(t *testing.T, id int64) store.Task {
	t.Helper()
	task, err := store.New(e.db).GetTask(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func (e *env) waitState(t *testing.T, id int64, state string) store.Task {
	t.Helper()
	schedtest.Eventually(t, "task state "+state, func() bool { return e.task(t, id).State == state })
	return e.task(t, id)
}

func TestDecide(t *testing.T) {
	owner, other, root := Viewer{ID: alex}, Viewer{ID: sam}, Viewer{ID: admin, Admin: true}
	for _, c := range []struct {
		name  string
		v     Viewer
		state string
		want  Rights
	}{
		{"owner queued", owner, StateQueued, Rights{See: true, Cancel: true}},
		{"owner running", owner, StateRunning, Rights{See: true, Cancel: true}},
		{"owner done", owner, StateDone, Rights{See: true}},
		{"owner failed", owner, StateFailed, Rights{See: true, Retry: true}},
		{"owner cancelled", owner, StateCancelled, Rights{See: true}},
		{"other running", other, StateRunning, Rights{}},
		{"other failed", other, StateFailed, Rights{}},
		{"admin running", root, StateRunning, Rights{Cancel: true}},
		{"admin queued", root, StateQueued, Rights{Cancel: true}},
		{"admin failed", root, StateFailed, Rights{}},
		{"admin done", root, StateDone, Rights{}},
		{"nobody", Viewer{}, StateQueued, Rights{}},
	} {
		if got := Decide(c.v, alex, c.state); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	// An administrator who owns the task is its owner.
	if got := Decide(Viewer{ID: admin, Admin: true}, admin, StateFailed); got != (Rights{See: true, Retry: true}) {
		t.Errorf("admin's own failed task: %+v", got)
	}
}

func TestQueuedRunningDone(t *testing.T) {
	e := newEnv(t, 1)
	id := e.enqueue(t, alex, "node-1")
	if got := e.task(t, id); got.State != StateQueued || got.Params != "{}" {
		t.Fatalf("new task: %+v", got)
	}
	e.work(t)
	run := e.kind.waitStart(t)
	if run.Attempt != 1 || run.InputNodeID != "node-1" || run.Owner != addon.UserID(alex) {
		t.Errorf("run: %+v", run)
	}
	ts, cursor, err := e.q.List(context.Background(), alex, 0)
	if err != nil || len(ts) != 1 || ts[0].State != StateRunning || ts[0].Progress != 0.5 {
		t.Fatalf("list while running: %+v, %v", ts, err)
	}
	if cursor != e.clock.Now().UnixMilli() {
		t.Errorf("cursor %d", cursor)
	}
	e.kind.verdict(id) <- verdict{out: "node-2"}
	done := e.waitState(t, id, StateDone)
	if done.Progress != 1 || done.OutputNodeID.String != "node-2" || !done.FinishedAt.Valid || done.ErrorCode.Valid {
		t.Errorf("done: %+v", done)
	}
	if e.kind.cleaned(id) != 0 {
		t.Error("a task that succeeded was cleaned up")
	}
	// Polling: nothing changed since the cursor once it is past.
	e.clock.Advance(time.Second)
	ts, _, _ = e.q.List(context.Background(), alex, e.clock.Now().UnixMilli())
	if len(ts) != 0 {
		t.Errorf("since after the end: %d tasks", len(ts))
	}
	// Nobody else lists it.
	if ts, _, _ := e.q.List(context.Background(), sam, 0); len(ts) != 0 {
		t.Errorf("another account lists %d tasks", len(ts))
	}
}

func TestFailedCleanedThenRetried(t *testing.T) {
	e := newEnv(t, 1)
	e.work(t)
	id := e.enqueue(t, alex, "node-1")
	e.kind.waitStart(t)
	e.kind.verdict(id) <- verdict{err: &addon.TaskError{Code: "too_large", Err: errors.New("big")}}
	failed := e.waitState(t, id, StateFailed)
	if failed.ErrorCode.String != "too_large" || e.kind.cleaned(id) != 1 {
		t.Errorf("failed: %+v, cleaned %d", failed, e.kind.cleaned(id))
	}
	ctx := context.Background()
	if _, err := e.q.Retry(ctx, Viewer{ID: sam}, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("retry by another account: %v", err)
	}
	if _, err := e.q.Retry(ctx, Viewer{ID: admin, Admin: true}, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("retry by an administrator: %v", err)
	}
	if _, err := e.q.Retry(ctx, Viewer{ID: alex}, id); err != nil {
		t.Fatal(err)
	}
	run := e.kind.waitStart(t)
	if run.Attempt != 2 {
		t.Errorf("attempt %d", run.Attempt)
	}
	e.kind.verdict(id) <- verdict{err: errors.New("plain")}
	failed = e.waitState(t, id, StateFailed)
	if failed.ErrorCode.String != "failed" {
		t.Errorf("an error without a code: %q", failed.ErrorCode.String)
	}
	// Cleaned before the second run (it followed one) and after it.
	if e.kind.cleaned(id) != 3 {
		t.Errorf("cleaned %d times, want 3", e.kind.cleaned(id))
	}
	if _, err := e.q.Retry(ctx, Viewer{ID: alex}, id); err != nil {
		t.Fatal(err)
	}
	e.kind.waitStart(t)
	if _, err := e.q.Retry(ctx, Viewer{ID: alex}, id); !errors.Is(err, ErrConflict) {
		t.Errorf("retry of a running task: %v", err)
	}
	e.kind.verdict(id) <- verdict{}
	e.waitState(t, id, StateDone)
}

func TestCancel(t *testing.T) {
	e := newEnv(t, 1)
	e.work(t)
	ctx := context.Background()
	running := e.enqueue(t, alex, "a")
	e.kind.waitStart(t)
	queued := e.enqueue(t, alex, "b")
	other := e.enqueue(t, sam, "c")

	// Another account sees nothing; the owner cancels the queued one.
	if err := e.q.Cancel(ctx, Viewer{ID: sam}, running); !errors.Is(err, ErrNotFound) {
		t.Errorf("cancel by another account: %v", err)
	}
	if _, err := e.q.Get(ctx, Viewer{ID: sam}, running); !errors.Is(err, ErrNotFound) {
		t.Errorf("get by another account: %v", err)
	}
	if _, err := e.q.Get(ctx, Viewer{ID: admin, Admin: true}, running); !errors.Is(err, ErrNotFound) {
		t.Errorf("get by an administrator: %v", err)
	}
	if err := e.q.Cancel(ctx, Viewer{ID: alex}, queued); err != nil {
		t.Fatal(err)
	}
	if got := e.task(t, queued); got.State != StateCancelled || got.Attempts != 0 {
		t.Errorf("queued, cancelled: %+v", got)
	}
	// The owner cancels the running one: its run stops and is cleaned.
	if err := e.q.Cancel(ctx, Viewer{ID: alex}, running); err != nil {
		t.Fatal(err)
	}
	if got := e.waitState(t, running, StateCancelled); got.Progress != 0.5 || e.kind.cleaned(running) != 1 {
		t.Errorf("running, cancelled: %+v, cleaned %d", got, e.kind.cleaned(running))
	}
	if err := e.q.Cancel(ctx, Viewer{ID: alex}, running); !errors.Is(err, ErrConflict) {
		t.Errorf("cancel twice: %v", err)
	}
	// An administrator cancels the task of another account.
	e.kind.waitStart(t)
	if err := e.q.Cancel(ctx, Viewer{ID: admin, Admin: true}, other); err != nil {
		t.Fatal(err)
	}
	e.waitState(t, other, StateCancelled)
	if err := e.q.Cancel(ctx, Viewer{ID: alex}, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("cancel of no task: %v", err)
	}
}

func TestLimitAndNeverTwice(t *testing.T) {
	e := newEnv(t, 2)
	var ids []int64
	for i := range 6 {
		ids = append(ids, e.enqueue(t, alex+int64(i%2), string(rune('a'+i))))
	}
	e.work(t)
	for range 3 {
		a, b := e.kind.waitStart(t), e.kind.waitStart(t)
		e.kind.noStart(t, e.clock)
		if e.kind.running.Load() != 2 {
			t.Fatalf("%d running, want 2", e.kind.running.Load())
		}
		e.kind.verdict(a.ID) <- verdict{}
		e.kind.verdict(b.ID) <- verdict{}
		e.waitState(t, a.ID, StateDone)
		e.waitState(t, b.ID, StateDone)
	}
	if m := e.kind.maxRunning.Load(); m != 2 {
		t.Errorf("at most %d at once, want 2", m)
	}
	for _, id := range ids {
		c, ok := e.kind.runs.Load(id)
		if !ok || c.(*atomic.Int32).Load() != 1 {
			t.Errorf("task %d did not run exactly once", id)
		}
	}
}

func TestFairBetweenAccounts(t *testing.T) {
	e := newEnv(t, 1)
	var alexIDs []int64
	for i := range 5 {
		alexIDs = append(alexIDs, e.enqueue(t, alex, string(rune('a'+i))))
	}
	samID := e.enqueue(t, sam, "s")
	e.work(t)
	order := []int64{}
	for range 6 {
		run := e.kind.waitStart(t)
		order = append(order, run.ID)
		e.clock.Advance(time.Second) // each start at its own millisecond
		e.kind.verdict(run.ID) <- verdict{}
		e.waitState(t, run.ID, StateDone)
	}
	// Alex's oldest first, then Sam's (never started), then Alex's.
	if order[0] != alexIDs[0] || order[1] != samID {
		t.Errorf("order %v: Sam's task (%d) did not come second", order, samID)
	}
}

func TestSameTaskOnceAndCap(t *testing.T) {
	e := newEnv(t, 1)
	ctx := context.Background()
	a := e.enqueue(t, alex, "same")
	if b := e.enqueue(t, alex, "same"); b != a {
		t.Errorf("the same task asked twice: %d and %d", a, b)
	}
	if c := e.enqueue(t, sam, "same"); c == a {
		t.Error("another account's task was merged")
	}
	other, err := e.q.Enqueue(ctx, Request{Owner: alex, Kind: "test.fake", InputNodeID: "same", Params: []byte(`{"w":1}`)})
	if err != nil || other.ID == a {
		t.Errorf("other params: %+v, %v", other, err)
	}
	for _, r := range []Request{
		{Owner: alex, Kind: "test.none"},
		{Owner: alex, Kind: "test.fake", Params: []byte("{")},
	} {
		if _, err := e.q.Enqueue(ctx, r); err == nil {
			t.Errorf("%+v queued", r)
		}
	}
	for i := 2; i < MaxActivePerOwner; i++ {
		e.enqueue(t, alex, string(rune(0x100+i)))
	}
	if _, err := e.q.Enqueue(ctx, Request{Owner: alex, Kind: "test.fake", InputNodeID: "one more"}); !errors.Is(err, ErrTooMany) {
		t.Errorf("past the cap: %v", err)
	}
	if _, err := e.q.Enqueue(ctx, Request{Owner: sam, Kind: "test.fake", InputNodeID: "one more"}); err != nil {
		t.Errorf("another account past alex's cap: %v", err)
	}
	// Once cancelled, the same task may be asked again.
	if err := e.q.Cancel(ctx, Viewer{ID: alex}, a); err != nil {
		t.Fatal(err)
	}
	if again := e.enqueue(t, alex, "same"); again == a {
		t.Error("a cancelled task came back instead of a new one")
	}
}

func TestRestartQueuesTheCutTask(t *testing.T) {
	e := newEnv(t, 1)
	e.work(t)
	id := e.enqueue(t, alex, "a")
	e.kind.waitStart(t)
	e.stop() // Orrby stops while it runs
	if got := e.task(t, id); got.State != StateRunning {
		t.Fatalf("after the stop: %s, want running until the next start", got.State)
	}
	if e.kind.cleaned(id) != 0 {
		t.Error("a task cut by a stop was cleaned at the stop")
	}
	// The next boot: a new queue on the same database.
	q2 := New(Options{DB: e.db, Clock: e.clock, Limit: 1})
	k2 := newFakeKind("test.fake")
	if err := q2.Register(k2); err != nil {
		t.Fatal(err)
	}
	e.q, e.kind = q2, k2
	e.work(t)
	run := k2.waitStart(t)
	if run.ID != id || run.Attempt != 2 || k2.cleaned(id) != 1 {
		t.Errorf("after the restart: %+v, cleaned %d", run, k2.cleaned(id))
	}
	k2.verdict(id) <- verdict{out: "x"}
	e.waitState(t, id, StateDone)
}

func TestUnregisteredKindWaits(t *testing.T) {
	e := newEnv(t, 1)
	e.work(t)
	id := e.enqueue(t, alex, "a")
	e.kind.waitStart(t)
	e.kind.verdict(id) <- verdict{}
	e.waitState(t, id, StateDone)
	if err := e.q.Suspend(context.Background(), "test.fake"); err != nil {
		t.Fatal(err)
	}
	// A task of a kind suspended (Orrby stops with its addon) waits.
	if _, err := e.q.q.InsertTask(context.Background(), store.InsertTaskParams{
		OwnerID: alex, Kind: "test.fake", Params: "{}", Now: e.clock.Now().UnixMilli(), MaxActive: MaxActivePerOwner,
	}); err != nil {
		t.Fatal(err)
	}
	e.q.signal()
	e.kind.noStart(t, e.clock)
	e.clock.Advance(pollEvery)
	e.kind.noStart(t, e.clock)
	k2 := newFakeKind("test.fake")
	if err := e.q.Register(k2); err != nil {
		t.Fatal(err)
	}
	k2.waitStart(t)
	if err := e.q.Register(newFakeKind("test.fake")); err == nil {
		t.Error("a kind registered twice")
	}
	if err := e.q.Register(newFakeKind("Bad")); err == nil {
		t.Error("an invalid kind name was registered")
	}
}

// A retired kind (its addon removed, stopped or in error): the running
// task stops, is cleaned up and fails as "unavailable", the queued one
// fails the same way, a new one is refused, and neither may be retried
// until the kind is back.
func TestRetiredKindFailsItsTasks(t *testing.T) {
	e := newEnv(t, 1)
	e.work(t)
	ctx := context.Background()
	running := e.enqueue(t, alex, "a")
	e.kind.waitStart(t)
	queued := e.enqueue(t, sam, "b")
	if err := e.q.Retire(ctx, "test.fake"); err != nil {
		t.Fatal(err)
	}
	// Retire returns once the running task is recorded and cleaned up.
	for _, id := range []int64{running, queued} {
		if got := e.task(t, id); got.State != StateFailed || got.ErrorCode.String != ErrorUnavailable || !got.FinishedAt.Valid {
			t.Errorf("task %d: %s %q", id, got.State, got.ErrorCode.String)
		}
	}
	if e.kind.cleaned(running) != 1 || e.kind.cleaned(queued) != 0 {
		t.Errorf("cleanups: running %d, queued %d", e.kind.cleaned(running), e.kind.cleaned(queued))
	}
	if _, err := e.q.Enqueue(ctx, Request{Owner: alex, Kind: "test.fake", InputNodeID: "c"}); !errors.Is(err, ErrUnknownKind) {
		t.Errorf("enqueue of a retired kind: %v", err)
	}
	if _, err := e.q.Retry(ctx, Viewer{ID: alex}, running); !errors.Is(err, ErrConflict) {
		t.Errorf("retry of a retired kind: %v", err)
	}
	// Back (the addon added again): its tasks may be retried.
	k2 := newFakeKind("test.fake")
	if err := e.q.Register(k2); err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.Retry(ctx, Viewer{ID: alex}, running); err != nil {
		t.Fatal(err)
	}
	if got := k2.waitStart(t); got.ID != running || got.Attempt != 2 {
		t.Errorf("retried: %+v", got)
	}
	k2.verdict(running) <- verdict{}
	e.waitState(t, running, StateDone)
}

// A retirement that comes while Enqueue inserts: the task fails at once
// instead of waiting for good.
func TestRetiredDuringEnqueue(t *testing.T) {
	e := newEnv(t, 1)
	ctx := context.Background()
	if err := e.q.Retire(ctx, "test.fake"); err != nil {
		t.Fatal(err)
	}
	// As if the kind were still known when Enqueue looked.
	e.q.mu.Lock()
	e.q.kinds["test.fake"] = e.kind
	e.q.mu.Unlock()
	if _, err := e.q.Enqueue(ctx, Request{Owner: alex, Kind: "test.fake", InputNodeID: "a"}); !errors.Is(err, ErrUnknownKind) {
		t.Fatalf("enqueue: %v", err)
	}
	var state, code string
	if err := e.db.QueryRowContext(ctx, `SELECT state, error_code FROM tasks WHERE input_node_id = 'a'`).Scan(&state, &code); err != nil {
		t.Fatal(err)
	}
	if state != StateFailed || code != ErrorUnavailable {
		t.Errorf("the task inserted meanwhile: %s %q", state, code)
	}
}

// A suspended kind (Orrby stops): the running task stops and stays
// running, with no cleanup, so that the next start queues it again.
func TestSuspendedKindLeavesItsTaskRunning(t *testing.T) {
	e := newEnv(t, 1)
	e.work(t)
	id := e.enqueue(t, alex, "a")
	e.kind.waitStart(t)
	if err := e.q.Suspend(context.Background(), "test.fake"); err != nil {
		t.Fatal(err)
	}
	if got := e.task(t, id); got.State != StateRunning || e.kind.cleaned(id) != 0 {
		t.Errorf("after the suspension: %s, cleaned %d", got.State, e.kind.cleaned(id))
	}
	e.q.mu.Lock()
	left := len(e.q.running)
	e.q.mu.Unlock()
	if left != 0 {
		t.Errorf("%d runs left", left)
	}
}

func TestPanicFails(t *testing.T) {
	e := newEnv(t, 1)
	e.work(t)
	id := e.enqueue(t, alex, "a")
	e.kind.waitStart(t)
	e.kind.verdict(id) <- verdict{panic: true}
	if got := e.waitState(t, id, StateFailed); got.ErrorCode.String != "internal" || e.kind.cleaned(id) != 1 {
		t.Errorf("after a panic: %+v, cleaned %d", got, e.kind.cleaned(id))
	}
	// The worker goes on.
	next := e.enqueue(t, alex, "b")
	e.kind.waitStart(t)
	e.kind.verdict(next) <- verdict{}
	e.waitState(t, next, StateDone)
}

func TestPurgeAfterAWeek(t *testing.T) {
	e := newEnv(t, 1)
	ctx := context.Background()
	now := e.clock.Now()
	at := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	for _, r := range []struct {
		state    string
		finished int64
	}{
		{StateDone, at(8 * 24 * time.Hour)},
		{StateFailed, at(7*24*time.Hour + time.Millisecond)},
		{StateCancelled, at(6 * 24 * time.Hour)},
		{StateDone, at(time.Hour)},
	} {
		if _, err := e.db.ExecContext(ctx, `INSERT INTO tasks (owner_id, kind, state, created_at, updated_at, finished_at)
			VALUES (1, 'test.fake', ?, 0, 0, ?)`, r.state, r.finished); err != nil {
			t.Fatal(err)
		}
	}
	// A queued task, however old, stays.
	if _, err := e.db.ExecContext(ctx, `INSERT INTO tasks (owner_id, kind, created_at, updated_at) VALUES (1, 'test.fake', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	n, err := e.q.Purge(ctx)
	if err != nil || n != 2 {
		t.Fatalf("purge: %d, %v; want 2", n, err)
	}
	var left int
	if err := e.db.QueryRowContext(ctx, `SELECT count(*) FROM tasks`).Scan(&left); err != nil || left != 3 {
		t.Errorf("%d tasks left, want 3 (%v)", left, err)
	}
}

func TestTaskErrorCode(t *testing.T) {
	for err, want := range map[error]string{
		errors.New("x"):                     "failed",
		&addon.TaskError{Code: "too_large"}: "too_large",
		&addon.TaskError{Code: "Bad Code"}:  "failed",
		&addon.TaskError{Code: ""}:          "failed",
	} {
		if got := addon.TaskErrorCode(err); got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
}

// The cap holds under requests at the same moment: with 98 tasks active,
// 30 Enqueue at once (or 30 Retry) leave exactly MaxActivePerOwner tasks
// active, the others refused with ErrTooMany. Repeated, as a race shows
// only now and then (before the fix: 102 tasks, once in five).
func TestCapHoldsUnderConcurrentRequests(t *testing.T) {
	e := newEnv(t, 1)
	ctx := context.Background()
	const already, asks = MaxActivePerOwner - 2, 30
	race := func(t *testing.T, rep int, retry bool) {
		t.Helper()
		if _, err := e.db.ExecContext(ctx, `DELETE FROM tasks`); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i + 1 < ?)
			INSERT INTO tasks (owner_id, kind, input_node_id, created_at, updated_at)
			SELECT 1, 'test.fake', 'active-' || i, 0, 0 FROM n`, already); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i + 1 < ?)
			INSERT INTO tasks (owner_id, kind, state, input_node_id, created_at, updated_at, finished_at)
			SELECT 1, 'test.fake', 'failed', 'failed-' || i, 0, 0, 0 FROM n`, asks); err != nil {
			t.Fatal(err)
		}
		var failed []int64
		rows, err := e.db.QueryContext(ctx, `SELECT id FROM tasks WHERE state = 'failed' ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			failed = append(failed, id)
		}
		if err := rows.Close(); err != nil || len(failed) != asks {
			t.Fatalf("%d failed tasks, %v", len(failed), err)
		}
		var wg sync.WaitGroup
		var ok, tooMany atomic.Int32
		for i := range asks {
			wg.Go(func() {
				var err error
				if retry {
					_, err = e.q.Retry(ctx, Viewer{ID: alex}, failed[i])
				} else {
					_, err = e.q.Enqueue(ctx, Request{Owner: alex, Kind: "test.fake", InputNodeID: fmt.Sprintf("new-%d", i)})
				}
				switch {
				case err == nil:
					ok.Add(1)
				case errors.Is(err, ErrTooMany):
					tooMany.Add(1)
				default:
					t.Errorf("rep %d: %v", rep, err)
				}
			})
		}
		wg.Wait()
		var active int
		if err := e.db.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE state IN ('queued', 'running')`).Scan(&active); err != nil {
			t.Fatal(err)
		}
		if active != MaxActivePerOwner || ok.Load() != 2 || tooMany.Load() != asks-2 {
			t.Fatalf("rep %d (retry %v): %d tasks active (want %d), %d accepted, %d refused",
				rep, retry, active, MaxActivePerOwner, ok.Load(), tooMany.Load())
		}
	}
	// The full count is for the long run; -short keeps enough repetitions
	// for the race to show (checked with the cap guard removed).
	enqueues, retries := 20, 5
	if testing.Short() {
		enqueues, retries = 3, 2
	}
	for rep := range enqueues {
		race(t, rep, false)
	}
	for rep := range retries {
		race(t, rep, true)
	}
}

// A retirement that comes while Retry queues a task again: the task fails
// again at once instead of waiting for good.
func TestRetiredDuringRetry(t *testing.T) {
	e := newEnv(t, 1)
	ctx := context.Background()
	var id int64
	if err := e.db.QueryRowContext(ctx, `INSERT INTO tasks (owner_id, kind, state, error_code, input_node_id, created_at, updated_at, finished_at)
		VALUES (1, 'test.fake', 'failed', 'failed', 'a', 0, 0, 0) RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := e.q.Retire(ctx, "test.fake"); err != nil {
		t.Fatal(err)
	}
	// As if the kind were still known when Retry looked.
	e.q.mu.Lock()
	e.q.kinds["test.fake"] = e.kind
	e.q.mu.Unlock()
	if _, err := e.q.Retry(ctx, Viewer{ID: alex}, id); !errors.Is(err, ErrConflict) {
		t.Fatalf("retry: %v", err)
	}
	if got := e.task(t, id); got.State != StateFailed || got.ErrorCode.String != ErrorUnavailable {
		t.Errorf("the task retried meanwhile: %s %q", got.State, got.ErrorCode.String)
	}
}

// A cleanup that fails before a task runs again (after a stop): the task
// does not run over what is left, fails as "cleanup", and may be retried.
func TestCleanupFailureBeforeRerunFails(t *testing.T) {
	e := newEnv(t, 1)
	e.work(t)
	id := e.enqueue(t, alex, "a")
	e.kind.waitStart(t)
	e.stop() // Orrby stops while it runs
	q2 := New(Options{DB: e.db, Clock: e.clock, Limit: 1})
	k2 := newFakeKind("test.fake")
	k2.failCleanup.Store(true)
	if err := q2.Register(k2); err != nil {
		t.Fatal(err)
	}
	e.q, e.kind = q2, k2
	e.work(t)
	got := e.waitState(t, id, StateFailed)
	if got.ErrorCode.String != ErrorCleanup || k2.cleaned(id) != 1 {
		t.Errorf("after a failed cleanup: %q, cleaned %d", got.ErrorCode.String, k2.cleaned(id))
	}
	if _, ran := k2.runs.Load(id); ran {
		t.Error("the task ran although its cleanup failed")
	}
	k2.failCleanup.Store(false)
	if _, err := e.q.Retry(context.Background(), Viewer{ID: alex}, id); err != nil {
		t.Fatal(err)
	}
	if run := k2.waitStart(t); run.ID != id || k2.cleaned(id) != 2 {
		t.Errorf("retried: %+v, cleaned %d", run, k2.cleaned(id))
	}
	k2.verdict(id) <- verdict{}
	e.waitState(t, id, StateDone)
}

// A task whose state changes in the database between the look at the
// queue and its claim (cancelled meanwhile) is not run; the next one is.
func TestClaimLostToAChangeDoesNotRun(t *testing.T) {
	e := newEnv(t, 1)
	var once sync.Once
	e.q.beforeClaim = func(id int64) {
		once.Do(func() {
			if _, err := e.db.ExecContext(context.Background(), `UPDATE tasks SET state = 'cancelled', finished_at = 1 WHERE id = ?`, id); err != nil {
				t.Error(err)
			}
		})
	}
	e.work(t)
	lost := e.enqueue(t, alex, "a")
	e.waitState(t, lost, StateCancelled)
	e.kind.noStart(t, e.clock)
	if got := e.task(t, lost); got.State != StateCancelled || got.Attempts != 0 {
		t.Errorf("the task changed meanwhile: %s, %d attempts", got.State, got.Attempts)
	}
	e.q.mu.Lock()
	left := len(e.q.running)
	e.q.mu.Unlock()
	if left != 0 {
		t.Errorf("%d runs left", left)
	}
	next := e.enqueue(t, alex, "b")
	if got := e.kind.waitStart(t); got.ID != next {
		t.Errorf("started %d, want %d", got.ID, next)
	}
	e.kind.verdict(next) <- verdict{}
	e.waitState(t, next, StateDone)
}

// The purge keeps a task still queued or running even with an old end
// date (inconsistent, but left by an error).
func TestPurgeKeepsActiveTasksWithAnEndDate(t *testing.T) {
	e := newEnv(t, 1)
	ctx := context.Background()
	old := e.clock.Now().Add(-30 * 24 * time.Hour).UnixMilli()
	for _, state := range []string{StateRunning, StateQueued, StateDone} {
		if _, err := e.db.ExecContext(ctx, `INSERT INTO tasks (owner_id, kind, state, input_node_id, created_at, updated_at, finished_at)
			VALUES (1, 'test.fake', ?, ?, 0, 0, ?)`, state, state, old); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := e.q.Purge(ctx); err != nil || n != 1 {
		t.Fatalf("purge: %d, %v; want 1 (the done task)", n, err)
	}
	var left []string
	rows, err := e.db.QueryContext(ctx, `SELECT state FROM tasks ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		left = append(left, s)
	}
	if err := rows.Close(); err != nil || len(left) != 2 || left[0] != StateRunning || left[1] != StateQueued {
		t.Errorf("left %v, want running and queued (%v)", left, err)
	}
}

// An active task never falls out of the list: with more finished tasks
// than the limit, the queued one (the oldest) is still listed.
func TestListKeepsActiveTasksPastTheLimit(t *testing.T) {
	e := newEnv(t, 1)
	ctx := context.Background()
	queued := e.enqueue(t, alex, "first")
	if _, err := e.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i + 1 < ?)
		INSERT INTO tasks (owner_id, kind, state, input_node_id, created_at, updated_at, finished_at)
		SELECT 1, 'test.fake', 'done', 'done-' || i, 0, 1, 1 FROM n`, ListLimit+1); err != nil {
		t.Fatal(err)
	}
	ts, _, err := e.q.List(ctx, alex, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != ListLimit || ts[0].ID != queued {
		first := int64(0)
		if len(ts) > 0 {
			first = ts[0].ID
		}
		t.Errorf("%d tasks, first %d; want %d with the queued %d first", len(ts), first, ListLimit, queued)
	}
}

// The poll of the web asks for what changed since its last answer and relies
// on the active tasks coming back whatever their date: their progress moves
// without a write, so a running task last written long ago is still listed.
func TestListReturnsActiveTasksOlderThanTheCursor(t *testing.T) {
	e := newEnv(t, 1)
	ctx := context.Background()
	if _, err := e.db.ExecContext(ctx, `INSERT INTO tasks (id, owner_id, kind, state, input_node_id, created_at, updated_at, started_at)
		VALUES (101, 1, 'test.fake', 'running', 'old-running', 1, 1, 1),
		       (102, 1, 'test.fake', 'queued', 'old-queued', 1, 1, NULL),
		       (103, 1, 'test.fake', 'done', 'old-done', 1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	ts, _, err := e.q.List(ctx, alex, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for _, task := range ts {
		got = append(got, task.ID)
	}
	if len(got) != 2 || !slices.Contains(got, 101) || !slices.Contains(got, 102) {
		t.Errorf("listed %v since a recent cursor, want the running 101 and the queued 102 and not the done 103", got)
	}
}

// lateKind's run ignores its context: it ends when the test says, with an
// output, as a run that was recording its result when it was cancelled.
type lateKind struct {
	started chan struct{}
	release chan struct{}
	cleaned atomic.Int32
}

func (k *lateKind) Kind() string { return "test.late" }

func (k *lateKind) Run(context.Context, addon.Task, func(float64)) (addon.TaskResult, error) {
	k.started <- struct{}{}
	<-k.release
	return addon.TaskResult{OutputNodeID: "made"}, nil
}

func (k *lateKind) Cleanup(context.Context, addon.Task) error { k.cleaned.Add(1); return nil }

// A run that succeeds after its task was cancelled ends done with its
// result, which is not cleaned up: the file it made exists.
func TestCancelledRunThatSucceeds(t *testing.T) {
	e := newEnv(t, 1)
	k := &lateKind{started: make(chan struct{}, 1), release: make(chan struct{})}
	if err := e.q.Register(k); err != nil {
		t.Fatal(err)
	}
	e.work(t)
	ctx := context.Background()
	task, err := e.q.Enqueue(ctx, Request{Owner: alex, Kind: "test.late", InputNodeID: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if room, err := e.q.Room(ctx, alex); err != nil || room != MaxActivePerOwner-1 {
		t.Errorf("room %d, %v", room, err)
	}
	<-k.started
	if err := e.q.Cancel(ctx, Viewer{ID: alex}, task.ID); err != nil {
		t.Fatal(err)
	}
	close(k.release)
	got := e.waitState(t, task.ID, StateDone)
	if got.OutputNodeID.String != "made" || got.Progress != 1 || k.cleaned.Load() != 0 {
		t.Errorf("done %+v, cleaned %d times", got, k.cleaned.Load())
	}
}
