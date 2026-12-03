package app

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/config"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
)

// fakeCore records what the core's tasks ran.
type fakeCore struct {
	mu     sync.Mutex
	order  []string
	counts map[string]int
	args   map[string]time.Duration

	// workerPanics: the first ones of the preview workers panic.
	workerPanics atomic.Int32
}

func newFakeCore() *fakeCore {
	return &fakeCore{counts: map[string]int{}, args: map[string]time.Duration{}}
}

func (f *fakeCore) record(name string, arg time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.order = append(f.order, name)
	f.counts[name]++
	if arg != 0 {
		f.args[name] = arg
	}
}

func (f *fakeCore) count(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.counts[name]
}

func (f *fakeCore) CleanSessionsOnce(context.Context) { f.record("sessions", 0) }
func (f *fakeCore) CleanUploadsOnce(_ context.Context, maxAge time.Duration) {
	f.record("uploads", maxAge)
}
func (f *fakeCore) PurgeTrash(_ context.Context, olderThan time.Duration) {
	f.record("trash", olderThan)
}
func (f *fakeCore) PurgeNodeChanges(_ context.Context, olderThan time.Duration) {
	f.record("changes", olderThan)
}
func (f *fakeCore) PurgeHistory(context.Context)       { f.record("history", 0) }
func (f *fakeCore) MarkStorageAtStart(context.Context) { f.record("mark", 0) }
func (f *fakeCore) SweepOrphans(context.Context)       { f.record("sweep", 0) }
func (f *fakeCore) ResetPreviewJobs(context.Context)   { f.record("reset", 0) }
func (f *fakeCore) PreviewWorkers() int                { return 2 }
func (f *fakeCore) PreviewWorker(ctx context.Context) {
	f.record("worker", 0)
	if f.workerPanics.Add(-1) >= 0 {
		panic("decoder")
	}
	<-ctx.Done()
}

func stopScheduler(t *testing.T, s *scheduler.Scheduler) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

// The tasks run as in 0.1.0: sessions, uploads and trash at start then
// every hour (and the change feed purge of v0.2); the storage marked at start, the orphan sweep an hour later
// then every day; the preview jobs freed, then the workers.
func TestCoreTasksKeepTheirSchedule(t *testing.T) {
	clock := schedtest.NewClock()
	sched := scheduler.New(scheduler.Options{Clock: clock})
	defer stopScheduler(t, sched)
	core := newFakeCore()
	if err := startCoreTasks(sched.Group(coreOwner), core, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	at := func(what string, want map[string]int) {
		t.Helper()
		schedtest.Eventually(t, what, func() bool {
			for name, n := range want {
				if core.count(name) != n {
					return false
				}
			}
			return true
		})
	}
	at("the start", map[string]int{
		"sessions": 1, "uploads": 1, "trash": 1, "changes": 1, "history": 1, "mark": 1, "sweep": 0, "reset": 1, "worker": 2,
	})
	// Five hourly tasks (the history purge among them) and the first sweep.
	clock.WaitTimers(t, 6)
	core.mu.Lock()
	order := slices.Clone(core.order)
	args := core.args
	core.mu.Unlock()
	if slices.Index(order, "reset") > slices.Index(order, "worker") {
		t.Errorf("a preview worker started before the jobs were freed: %v", order)
	}
	if args["uploads"] != 24*time.Hour || args["trash"] != 30*24*time.Hour || args["changes"] != 7*24*time.Hour {
		t.Errorf("uploads max age %s, trash retention %s, change feed retention %s",
			args["uploads"], args["trash"], args["changes"])
	}

	clock.Advance(59 * time.Minute)
	clock.WaitTimers(t, 6)
	if core.count("sessions") != 1 || core.count("sweep") != 0 {
		t.Fatal("a task ran before its hour")
	}
	clock.Advance(time.Minute)
	at("one hour", map[string]int{"sessions": 2, "uploads": 2, "trash": 2, "changes": 2, "history": 2, "sweep": 1})
	for h := 2; h <= 25; h++ {
		clock.WaitTimers(t, 6)
		clock.Advance(time.Hour)
		sweeps := 1
		if h == 25 {
			sweeps = 2
		}
		at("the next hour", map[string]int{"sessions": h + 1, "trash": h + 1, "changes": h + 1, "sweep": sweeps})
	}
	if n := core.count("mark"); n != 1 {
		t.Errorf("storage marked %d times", n)
	}
	if n := core.count("reset"); n != 1 || core.count("worker") != 2 {
		t.Errorf("preview jobs freed %d times, %d workers started", n, core.count("worker"))
	}
}

// A preview worker panicking three times within 10 minutes calls
// OnTooManyPanics once; it is started again and the other tasks keep
// running.
func TestCoreTaskPanicsAreCountedAndRestarted(t *testing.T) {
	clock := schedtest.NewClock()
	var calls atomic.Int32
	sched := scheduler.New(scheduler.Options{Clock: clock, OnTooManyPanics: func(owner string) {
		if owner == coreOwner {
			calls.Add(1)
		}
	}})
	defer stopScheduler(t, sched)
	core := newFakeCore()
	core.workerPanics.Store(4)
	if err := startCoreTasks(sched.Group(coreOwner), core, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	// Two workers panic at start, then once more each after 1 s: four
	// panics, then both wait for their context.
	schedtest.Eventually(t, "the first panics", func() bool { return core.count("worker") == 2 })
	clock.WaitTimers(t, 8)
	clock.Advance(time.Second)
	schedtest.Eventually(t, "the restarts", func() bool { return core.count("worker") == 4 })
	clock.WaitTimers(t, 8)
	clock.Advance(2 * time.Second)
	schedtest.Eventually(t, "the last restarts", func() bool { return core.count("worker") == 6 })
	schedtest.Eventually(t, "the callback", func() bool { return calls.Load() == 1 })
	clock.WaitTimers(t, 6)
	clock.Advance(time.Hour)
	schedtest.Eventually(t, "the hourly cleanups", func() bool {
		return core.count("sessions") == 2 && core.count("trash") == 2 && core.count("sweep") == 1
	})
	if calls.Load() != 1 {
		t.Fatalf("OnTooManyPanics called %d times", calls.Load())
	}
}

// taskCore is a core that runs the task queue (#228).
type taskCore struct{ *fakeCore }

func (f taskCore) TaskWorker(ctx context.Context) { f.record("task worker", 0); <-ctx.Done() }
func (f taskCore) PurgeTasks(context.Context)     { f.record("task purge", 0) }

// The task queue's worker starts once, and its purge runs at start, then
// every hour with the other cleanups.
func TestCoreTasksRunTheTaskQueue(t *testing.T) {
	clock := schedtest.NewClock()
	sched := scheduler.New(scheduler.Options{Clock: clock})
	defer stopScheduler(t, sched)
	core := taskCore{newFakeCore()}
	if err := startCoreTasks(sched.Group(coreOwner), core, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	schedtest.Eventually(t, "the start", func() bool {
		return core.count("task worker") == 1 && core.count("task purge") == 1 && core.count("mark") == 1
	})
	// Six hourly tasks now (the task purge among them) and the first sweep.
	clock.WaitTimers(t, 7)
	clock.Advance(cleanupEvery)
	schedtest.Eventually(t, "an hour later", func() bool { return core.count("task purge") == 2 })
	if n := core.count("task worker"); n != 1 {
		t.Errorf("the worker started %d times", n)
	}
}

// ORRBY_HEAVY_JOBS is the number of tasks the queue runs at once.
func TestTaskQueueLimitFollowsHeavyJobs(t *testing.T) {
	for _, jobs := range []int{1, 3, 8} {
		q := newTaskQueue(config.Config{HeavyJobs: jobs}, nil, slog.New(slog.DiscardHandler), nil)
		if q.Limit() != jobs {
			t.Errorf("HeavyJobs %d: the queue runs %d tasks at once", jobs, q.Limit())
		}
	}
}
