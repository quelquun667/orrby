package addonhost

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/tasks"
)

// SessionAlive is false once the account may no longer use the addon that
// asks (#78): the devices' socket closes at its next ping (checkSessions,
// every pingEvery). Another addon closed to it changes nothing; opened
// again, the session is alive again; a read error is an error, never
// "alive".
func TestSessionAliveFollowsTheRule(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "probe")
	probe := &fake{id: "probe"}
	reg, _ := newRegistryWith(t, database, nil, probe)
	core := fakeCore{closed: map[int64]map[string]bool{}}
	if err := reg.Boot(t.Context(), core); err != nil {
		t.Fatal(err)
	}
	h := *probe.host.Load()
	ctx := t.Context()
	if _, err := database.ExecContext(ctx, `INSERT INTO users (id, username) VALUES (7, 'alex');
		INSERT INTO sessions (user_id, token_hash, expires_at) VALUES (7, x'010203', unixepoch() + 3600)`); err != nil {
		t.Fatal(err)
	}
	a, ok := h.Caller(api.ContextWithSession(ctx, store.User{ID: 7, Username: "alex"}, []byte{1, 2, 3}))
	if !ok {
		t.Fatal("no caller")
	}
	alive := func() bool {
		t.Helper()
		ok, err := h.SessionAlive(ctx, 7, a.Session)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !alive() {
		t.Fatal("no rule (as after the update): not alive")
	}
	core.closed[7] = map[string]bool{"notes": true}
	if !alive() {
		t.Error("another addon closed: not alive")
	}
	core.closed[7]["probe"] = true
	if alive() {
		t.Error("the addon closed to the account: still alive")
	}
	delete(core.closed, 7)
	if !alive() {
		t.Error("opened again: not alive")
	}
	reg.core = fakeCore{err: errors.New("disk on fire")}
	if ok, err := h.SessionAlive(ctx, 7, a.Session); err == nil || ok {
		t.Errorf("a read error: %v, %v; want false and an error", ok, err)
	}
}

// untilState waits, without a time limit of its own (the run is slower
// under -race; go test -timeout ends a hang), for the task's state.
func untilState(t *testing.T, e *taskEnv, id int64, want string) {
	t.Helper()
	for {
		s, code := e.state(t, id)
		if s == want {
			return
		}
		if s == tasks.StateDone || s == tasks.StateFailed || s == tasks.StateCancelled {
			t.Fatalf("task %d ended %s (%q), want %s", id, s, code, want)
		}
		time.Sleep(time.Millisecond)
	}
}

// gateKind runs until release is closed unless its params say "quick", and
// counts its runs.
type gateKind struct {
	runs    atomic.Int32
	started chan int64
	release chan struct{}
}

func (*gateKind) Kind() string { return "conv.image" }

func (k *gateKind) Run(ctx context.Context, t addon.Task, _ func(float64)) (addon.TaskResult, error) {
	k.runs.Add(1)
	if strings.Contains(string(t.Params), "quick") {
		return addon.TaskResult{}, nil
	}
	k.started <- t.ID
	select {
	case <-k.release:
		return addon.TaskResult{}, nil
	case <-ctx.Done():
		return addon.TaskResult{}, ctx.Err()
	}
}

func (*gateKind) Cleanup(context.Context, addon.Task) error { return nil }

// The tasks of an addon closed to their owner (#78): Enqueue is refused; a
// task already running goes to its end; one queued before, and a retry,
// fail at their start as a retired kind's ("unavailable") without the
// addon's Run; opened again, a retry runs.
func TestTasksOfAClosedAddon(t *testing.T) {
	database := testDB(t)
	ctx := t.Context()
	if _, err := database.ExecContext(ctx, `INSERT INTO users (id, username, is_admin) VALUES (1, 'alex', 0)`); err != nil {
		t.Fatal(err)
	}
	kind := &gateKind{started: make(chan int64, 4), release: make(chan struct{})}
	queue := tasks.New(tasks.Options{DB: database, Limit: 1})
	wctx, cancel := context.WithCancel(context.Background())
	worked := make(chan struct{})
	go func() { queue.Work(wctx); close(worked) }()
	conv := &fake{id: "conv", start: func(_ context.Context, h addon.Host) error { return h.Tasks().Register(kind) }}
	sched := scheduler.New(scheduler.Options{MinBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
	reg := New(Options{DB: database, Addons: []addon.Addon{conv}, Scheduler: sched, Tasks: queue,
		StartTimeout: 2 * time.Second, BackupDir: t.TempDir(), DrainTimeout: time.Second})
	t.Cleanup(func() {
		reg.Stop()
		_ = sched.Stop(context.Background())
		cancel()
		<-worked
	})
	markAdded(t, database, "conv")
	core := fakeCore{closed: map[int64]map[string]bool{}}
	if err := reg.Boot(ctx, core); err != nil {
		t.Fatal(err)
	}
	e := &taskEnv{reg: reg, addon: conv}
	enqueue := func(params string) (int64, error) {
		return e.host().Tasks().Enqueue(ctx, addon.TaskRequest{Owner: 1, Kind: "conv.image", Params: []byte(params)})
	}
	running, err := enqueue(`{}`)
	if err != nil {
		t.Fatal(err)
	}
	<-kind.started // no time limit: go test -timeout ends a hang
	queued, err := enqueue(`{"n":2}`)
	if err != nil {
		t.Fatal(err)
	}

	core.closed[1] = map[string]bool{"conv": true}
	if _, err := enqueue(`{"quick":1}`); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("Enqueue closed: %v, want ErrNotFound", err)
	}
	close(kind.release)
	untilState(t, e, running, tasks.StateDone)
	untilState(t, e, queued, tasks.StateFailed)
	if _, code := e.state(t, queued); code != tasks.ErrorUnavailable {
		t.Errorf("the queued task failed with %q, want %q", code, tasks.ErrorUnavailable)
	}
	if n := kind.runs.Load(); n != 1 {
		t.Errorf("the addon's Run was called %d times, want 1 (the task already running)", n)
	}

	// A retry is queued by the queue (the core's route answers it as
	// retired), and refused again at its start.
	alex := tasks.Viewer{ID: 1}
	if _, err := queue.Retry(ctx, alex, queued); err != nil {
		t.Fatal(err)
	}
	untilState(t, e, queued, tasks.StateFailed)
	if n := kind.runs.Load(); n != 1 {
		t.Errorf("a retry ran the addon's Run while closed (%d runs)", n)
	}

	// Opened again: the retry runs.
	delete(core.closed, 1)
	if _, err := queue.Retry(ctx, alex, queued); err != nil {
		t.Fatal(err)
	}
	<-kind.started // no time limit: go test -timeout ends a hang
	untilState(t, e, queued, tasks.StateDone)
}

// An error reading the rule refuses Enqueue with that error (#78), never as
// a component closed to the account (ErrNotFound, which its route answers
// 404), and nothing is queued.
func TestEnqueueWhenTheRuleCannotBeRead(t *testing.T) {
	boom := errors.New("disk on fire")
	e := taskRegistryWith(t, fakeCore{err: boom})
	_, err := e.host().Tasks().Enqueue(t.Context(), addon.TaskRequest{Owner: 1, Kind: "conv.image", Params: []byte(`{}`)})
	if !errors.Is(err, boom) || errors.Is(err, addon.ErrNotFound) {
		t.Errorf("Enqueue, the rule unreadable: %v; want the read error, not ErrNotFound", err)
	}
	if n := count(t, e.reg.db, `SELECT count(*) FROM tasks`); n != 0 {
		t.Errorf("%d tasks queued, want none", n)
	}
}
