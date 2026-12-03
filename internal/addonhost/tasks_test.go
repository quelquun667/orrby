package addonhost

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
	"github.com/quelquun667/orrby/internal/tasks"
)

// convKind is a task kind for the tests only: a run with {"block":true}
// waits for its context, any other one makes nothing and succeeds.
type convKind struct {
	started chan int64
	cleaned atomic.Int32
}

func (*convKind) Kind() string { return "conv.image" }

func (k *convKind) Run(ctx context.Context, t addon.Task, progress func(float64)) (addon.TaskResult, error) {
	progress(0.5)
	if strings.Contains(string(t.Params), "block") {
		k.started <- t.ID
		<-ctx.Done()
		return addon.TaskResult{}, ctx.Err()
	}
	return addon.TaskResult{}, nil
}

func (k *convKind) Cleanup(context.Context, addon.Task) error {
	k.cleaned.Add(1)
	return nil
}

// otherKind is a kind named after another addon.
type otherKind struct{ convKind }

func (*otherKind) Kind() string { return "notes.image" }

type taskEnv struct {
	reg   *Registry
	sched *scheduler.Scheduler
	queue *tasks.Queue
	addon *fake
	kind  *convKind
}

// taskRegistry starts a registry whose addon conv registers convKind, with
// a running task queue of one slot.
func taskRegistry(t *testing.T) *taskEnv {
	t.Helper()
	return taskRegistryWith(t, fakeCore{})
}

// taskRegistryWith is taskRegistry with the levels core gives.
func taskRegistryWith(t *testing.T, core fakeCore) *taskEnv {
	t.Helper()
	database := testDB(t)
	if _, err := database.ExecContext(t.Context(), `INSERT INTO users (id, username, is_admin) VALUES (1, 'alex', 0)`); err != nil {
		t.Fatal(err)
	}
	e := &taskEnv{kind: &convKind{started: make(chan int64, 10)}}
	e.queue = tasks.New(tasks.Options{DB: database, Limit: 1})
	ctx, cancel := context.WithCancel(context.Background())
	worked := make(chan struct{})
	go func() { e.queue.Work(ctx); close(worked) }()
	e.addon = &fake{id: "conv", start: func(_ context.Context, h addon.Host) error {
		if err := h.Tasks().Register(&otherKind{}); err == nil {
			return errors.New("a kind named after another addon was registered")
		}
		return h.Tasks().Register(e.kind)
	}}
	e.sched = scheduler.New(scheduler.Options{MinBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
	e.reg = New(Options{DB: database, Addons: []addon.Addon{e.addon}, Scheduler: e.sched, Tasks: e.queue,
		StartTimeout: 2 * time.Second, BackupDir: t.TempDir(), DrainTimeout: time.Second})
	t.Cleanup(func() {
		e.reg.Stop()
		_ = e.sched.Stop(context.Background())
		cancel()
		<-worked
	})
	markAdded(t, database, "conv")
	if err := e.reg.Boot(t.Context(), core); err != nil {
		t.Fatal(err)
	}
	if got := lastError(t, database, "conv"); got.Valid {
		t.Fatalf("conv in error: %s", got.String)
	}
	return e
}

func (e *taskEnv) host() addon.Host { return *e.addon.host.Load() }

func (e *taskEnv) enqueue(t *testing.T, params string) int64 {
	t.Helper()
	id, err := e.host().Tasks().Enqueue(t.Context(), addon.TaskRequest{Owner: 1, Kind: "conv.image", Params: []byte(params)})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *taskEnv) state(t *testing.T, id int64) (string, string) {
	t.Helper()
	var state string
	var code *string
	if err := e.reg.db.QueryRowContext(t.Context(), `SELECT state, error_code FROM tasks WHERE id = ?`, id).Scan(&state, &code); err != nil {
		t.Fatal(err)
	}
	if code == nil {
		return state, ""
	}
	return state, *code
}

func (e *taskEnv) waitState(t *testing.T, id int64, want string) {
	t.Helper()
	schedtest.Eventually(t, "task "+want, func() bool { s, _ := e.state(t, id); return s == want })
}

func (e *taskEnv) waitStart(t *testing.T) int64 {
	t.Helper()
	select {
	case id := <-e.kind.started:
		return id
	case <-time.After(5 * time.Second):
		t.Fatal("no task started")
		return 0
	}
}

// An addon registers its kind through its Host, queues a task that runs
// to its end; once it is removed, its running task stops, is cleaned up and
// fails as unavailable, its queued one fails the same way, and its Host
// refuses new tasks.
func TestAddonTasksRunThenFailOnceRemoved(t *testing.T) {
	e := taskRegistry(t)
	done := e.enqueue(t, `{"n":1}`)
	e.waitState(t, done, tasks.StateDone)

	if _, err := e.host().Tasks().Enqueue(t.Context(), addon.TaskRequest{Owner: 1, Kind: "notes.image"}); err == nil {
		t.Error("a task of another addon's kind was queued")
	}
	if _, err := e.host().Tasks().Enqueue(t.Context(), addon.TaskRequest{Owner: 1, Kind: "conv.image", Params: []byte("[")}); err == nil {
		t.Error("invalid params were queued")
	}

	running := e.enqueue(t, `{"block":true}`)
	if got := e.waitStart(t); got != running {
		t.Fatalf("started %d, want %d", got, running)
	}
	queued := e.enqueue(t, `{"n":2}`)
	if s, _ := e.state(t, queued); s != tasks.StateQueued {
		t.Fatalf("second task: %s", s)
	}
	old := e.host()

	mustApply(t, e.reg, Change{ID: "conv", Remove: true})
	for _, id := range []int64{running, queued} {
		if s, code := e.state(t, id); s != tasks.StateFailed || code != tasks.ErrorUnavailable {
			t.Errorf("task %d after the removal: %s %q", id, s, code)
		}
	}
	if n := e.kind.cleaned.Load(); n != 1 {
		t.Errorf("%d cleanups, want 1 (the running task)", n)
	}
	if _, err := old.Tasks().Enqueue(t.Context(), addon.TaskRequest{Owner: 1, Kind: "conv.image"}); !errors.Is(err, addon.ErrStopped) {
		t.Errorf("enqueue on a removed addon's Host: %v", err)
	}
	if err := old.Tasks().Register(&convKind{}); !errors.Is(err, addon.ErrStopped) {
		t.Errorf("register on a removed addon's Host: %v", err)
	}

	// Added again: its kind is back, and the failed task may be retried.
	mustApply(t, e.reg, Change{ID: "conv"})
	if _, err := e.queue.Retry(t.Context(), tasks.Viewer{ID: 1}, queued); err != nil {
		t.Fatal(err)
	}
	e.waitState(t, queued, tasks.StateDone)
}

// While Orrby stops, an addon's tasks are left for the next start: the
// running one stays running (the next Work queues it again), the queued
// one waits.
func TestAddonTasksWaitWhileOrrbyStops(t *testing.T) {
	e := taskRegistry(t)
	running := e.enqueue(t, `{"block":true}`)
	e.waitStart(t)
	queued := e.enqueue(t, `{"n":2}`)
	e.reg.Stop()
	if s, _ := e.state(t, running); s != tasks.StateRunning {
		t.Errorf("running task after the stop: %s", s)
	}
	if s, _ := e.state(t, queued); s != tasks.StateQueued {
		t.Errorf("queued task after the stop: %s", s)
	}
	if n := e.kind.cleaned.Load(); n != 0 {
		t.Errorf("%d cleanups at the stop", n)
	}
}

// A registry without a queue (tests) answers an error, never a panic.
func TestHostTasksWithoutQueue(t *testing.T) {
	database := testDB(t)
	_, h := startedHost(t, database, fakeCore{})
	if err := h.Tasks().Register(&convKind{}); err == nil {
		t.Error("a kind was registered with no queue")
	}
}

// Host.Tasks().Enqueue refuses a task its owner could not have asked for:
// in a request signed in as another account, or on an input the owner may
// not read (none, or drop only).
func TestHostTasksEnqueueChecksTheOwner(t *testing.T) {
	e := taskRegistryWith(t, fakeCore{levels: map[int64]map[string]access.Level{
		1: {"readable": access.Read, "dropOnly": access.Drop},
		2: {"secret": access.Full},
	}})
	ask := func(ctx context.Context, input, params string) error {
		_, err := e.host().Tasks().Enqueue(ctx, addon.TaskRequest{Owner: 1, Kind: "conv.image", InputNodeID: input, Params: []byte(params)})
		return err
	}
	for _, input := range []string{"secret", "dropOnly", "missing"} {
		if err := ask(t.Context(), input, ""); !errors.Is(err, addon.ErrNotFound) {
			t.Errorf("input %s: %v, want ErrNotFound", input, err)
		}
	}
	asSam := api.ContextWithUser(t.Context(), store.User{ID: 2, Username: "sam"})
	if err := ask(asSam, "readable", ""); !errors.Is(err, addon.ErrForbidden) {
		t.Errorf("asked by another account: %v, want ErrForbidden", err)
	}
	if err := ask(asSam, "", `{"n":1}`); !errors.Is(err, addon.ErrForbidden) {
		t.Errorf("asked by another account, no input: %v, want ErrForbidden", err)
	}
	asAlex := api.ContextWithUser(t.Context(), store.User{ID: 1, Username: "alex"})
	if err := ask(asAlex, "readable", ""); err != nil {
		t.Errorf("asked by the owner: %v", err)
	}
	// Outside a request (a scheduled job), only the input is checked.
	if err := ask(t.Context(), "readable", `{"n":2}`); err != nil {
		t.Errorf("outside a request: %v", err)
	}
	var n int
	if err := e.reg.db.QueryRowContext(t.Context(), `SELECT count(*) FROM tasks`).Scan(&n); err != nil || n != 2 {
		t.Errorf("%d tasks queued, want 2 (%v)", n, err)
	}
}
