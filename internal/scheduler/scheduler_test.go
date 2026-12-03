package scheduler_test

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
)

func stop(t *testing.T, s *scheduler.Scheduler) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

// The first run comes after first, the next ones every interval after it.
func TestEveryFirstRunAndInterval(t *testing.T) {
	clock := schedtest.NewClock()
	s := scheduler.New(scheduler.Options{Clock: clock})
	defer stop(t, s)
	var runs atomic.Int32
	if err := s.Group("core").Every("sweep", time.Hour, 24*time.Hour, func(context.Context) { runs.Add(1) }); err != nil {
		t.Fatal(err)
	}
	clock.WaitTimers(t, 1)
	clock.Advance(59 * time.Minute)
	clock.WaitTimers(t, 1)
	if n := runs.Load(); n != 0 {
		t.Fatalf("ran %d times before the first hour", n)
	}
	clock.Advance(time.Minute)
	schedtest.Eventually(t, "the first run", func() bool { return runs.Load() == 1 })
	clock.WaitTimers(t, 1)
	clock.Advance(23 * time.Hour)
	clock.WaitTimers(t, 1)
	if n := runs.Load(); n != 1 {
		t.Fatalf("ran %d times before the interval", n)
	}
	clock.Advance(time.Hour)
	schedtest.Eventually(t, "the second run", func() bool { return runs.Load() == 2 })
}

// first = 0 runs at once (the hourly cleanups of 0.1.0 ran at start).
func TestEveryZeroFirstRunsAtOnce(t *testing.T) {
	clock := schedtest.NewClock()
	s := scheduler.New(scheduler.Options{Clock: clock})
	defer stop(t, s)
	var runs atomic.Int32
	if err := s.Group("core").Every("sessions", 0, time.Hour, func(context.Context) { runs.Add(1) }); err != nil {
		t.Fatal(err)
	}
	schedtest.Eventually(t, "the run at start", func() bool { return runs.Load() == 1 })
	clock.WaitTimers(t, 1)
	clock.Advance(time.Hour)
	schedtest.Eventually(t, "the run an hour later", func() bool { return runs.Load() == 2 })
}

// Runs of one task never overlap: the interval counts from the end of a run.
func TestEveryRunsDoNotOverlap(t *testing.T) {
	clock := schedtest.NewClock()
	s := scheduler.New(scheduler.Options{Clock: clock})
	defer stop(t, s)
	var running, most, runs atomic.Int32
	release := make(chan struct{})
	err := s.Group("core").Every("slow", 0, time.Minute, func(context.Context) {
		n := running.Add(1)
		if n > most.Load() {
			most.Store(n)
		}
		<-release
		running.Add(-1)
		runs.Add(1)
	})
	if err != nil {
		t.Fatal(err)
	}
	schedtest.Eventually(t, "the first run", func() bool { return running.Load() == 1 })
	clock.Advance(time.Hour) // no timer armed while it runs
	if clock.Timers() != 0 {
		t.Fatal("a timer was armed during a run")
	}
	close(release)
	clock.WaitTimers(t, 1)
	clock.Advance(time.Minute)
	schedtest.Eventually(t, "the second run", func() bool { return runs.Load() == 2 })
	if most.Load() != 1 {
		t.Fatalf("%d runs at once", most.Load())
	}
}

// Three panics within 10 minutes call OnTooManyPanics once; the task keeps
// running at its interval, and so does the rest of the group.
func TestTooManyPanicsCallsBackOnce(t *testing.T) {
	clock := schedtest.NewClock()
	var calls atomic.Int32
	var owner atomic.Value
	s := scheduler.New(scheduler.Options{Clock: clock, OnTooManyPanics: func(o string) {
		owner.Store(o)
		calls.Add(1)
	}})
	defer stop(t, s)
	g := s.Group("notes")
	var runs, others atomic.Int32
	if err := g.Every("index", 0, 3*time.Minute, func(context.Context) {
		runs.Add(1)
		panic("broken index")
	}); err != nil {
		t.Fatal(err)
	}
	if err := g.Every("other", 0, time.Hour, func(context.Context) { others.Add(1) }); err != nil {
		t.Fatal(err)
	}
	schedtest.Eventually(t, "both first runs", func() bool { return runs.Load() == 1 && others.Load() == 1 })
	for want := int32(2); want <= 5; want++ {
		clock.WaitTimers(t, 2)
		clock.Advance(3 * time.Minute)
		schedtest.Eventually(t, "the next run", func() bool { return runs.Load() == want })
	}
	// Runs at 0, 3, 6, 9 and 12 min: the third panic (6 min) trips it.
	schedtest.Eventually(t, "the callback", func() bool { return calls.Load() == 1 })
	clock.WaitTimers(t, 2)
	if calls.Load() != 1 {
		t.Fatalf("OnTooManyPanics called %d times", calls.Load())
	}
	if owner.Load() != "notes" {
		t.Fatalf("OnTooManyPanics called with %v", owner.Load())
	}
}

// Panics further apart than the window never add up to the limit.
func TestPanicsOutsideTheWindowDoNotCount(t *testing.T) {
	clock := schedtest.NewClock()
	var calls atomic.Int32
	s := scheduler.New(scheduler.Options{Clock: clock, OnTooManyPanics: func(string) { calls.Add(1) }})
	defer stop(t, s)
	var runs atomic.Int32
	if err := s.Group("core").Every("flaky", 0, 6*time.Minute, func(context.Context) {
		runs.Add(1)
		panic("flaky")
	}); err != nil {
		t.Fatal(err)
	}
	for want := int32(2); want <= 6; want++ {
		schedtest.Eventually(t, "the run", func() bool { return runs.Load() == want-1 })
		clock.WaitTimers(t, 1)
		clock.Advance(6 * time.Minute)
	}
	schedtest.Eventually(t, "the last run", func() bool { return runs.Load() == 6 })
	if calls.Load() != 0 {
		t.Fatalf("OnTooManyPanics called %d times for panics 6 minutes apart", calls.Load())
	}
}

// A function started with Go that panics runs again after the backoff.
func TestGoRestartsAfterBackoff(t *testing.T) {
	clock := schedtest.NewClock()
	s := scheduler.New(scheduler.Options{Clock: clock})
	defer stop(t, s)
	var starts atomic.Int32
	if err := s.Group("core").Go("previews", func(ctx context.Context) {
		if starts.Add(1) <= 2 {
			panic("decoder")
		}
		<-ctx.Done()
	}); err != nil {
		t.Fatal(err)
	}
	schedtest.Eventually(t, "the first start", func() bool { return starts.Load() == 1 })
	clock.WaitTimers(t, 1)
	clock.Advance(999 * time.Millisecond)
	clock.WaitTimers(t, 1)
	if starts.Load() != 1 {
		t.Fatal("started again before the backoff")
	}
	clock.Advance(time.Millisecond)
	schedtest.Eventually(t, "the second start", func() bool { return starts.Load() == 2 })
	// The backoff doubled.
	clock.WaitTimers(t, 1)
	clock.Advance(time.Second)
	clock.WaitTimers(t, 1)
	if starts.Load() != 2 {
		t.Fatal("the backoff did not double")
	}
	clock.Advance(time.Second)
	schedtest.Eventually(t, "the third start", func() bool { return starts.Load() == 3 })
}

// A callback that stops the group does not wait for itself.
func TestCallbackMayStopTheGroup(t *testing.T) {
	clock := schedtest.NewClock()
	var g *scheduler.Group
	stopped := make(chan error, 1)
	s := scheduler.New(scheduler.Options{Clock: clock, PanicLimit: 1, OnTooManyPanics: func(string) {
		stopped <- g.Stop(context.Background())
	}})
	defer stop(t, s)
	g = s.Group("video")
	if err := g.Every("poster", 0, time.Hour, func(context.Context) { panic("poster") }); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the callback could not stop the group")
	}
	if err := g.Go("late", func(context.Context) {}); !errors.Is(err, scheduler.ErrStopped) {
		t.Fatalf("Go after Stop: %v", err)
	}
}

// Stop cancels every task, waits for them and leaves no goroutine.
func TestStopLeavesNoGoroutine(t *testing.T) {
	before := orrbyGoroutines()
	s := scheduler.New(scheduler.Options{})
	core := s.Group("core")
	addon := s.Group("notes")
	for _, g := range []*scheduler.Group{core, addon} {
		if err := g.Every("tick", 0, time.Millisecond, func(context.Context) {}); err != nil {
			t.Fatal(err)
		}
		if err := g.Go("worker", func(ctx context.Context) { <-ctx.Done() }); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(10 * time.Millisecond)
	stop(t, s)
	schedtest.Eventually(t, "the goroutines to end", func() bool { return orrbyGoroutines() == before })
	if err := core.Go("late", func(context.Context) {}); !errors.Is(err, scheduler.ErrStopped) {
		t.Fatalf("Go after Stop: %v", err)
	}
	if err := s.Group("late").Every("x", 0, time.Hour, func(context.Context) {}); !errors.Is(err, scheduler.ErrStopped) {
		t.Fatalf("a group made after Stop started a task: %v", err)
	}
}

// A task that ignores its context makes Stop return at its deadline.
func TestStopGivesUpAtItsDeadline(t *testing.T) {
	s := scheduler.New(scheduler.Options{})
	release := make(chan struct{})
	defer close(release)
	started := make(chan struct{})
	if err := s.Group("core").Go("stuck", func(context.Context) {
		close(started)
		<-release
	}); err != nil {
		t.Fatal(err)
	}
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := s.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop: %v", err)
	}
}

func TestEveryRefusesANonPositiveInterval(t *testing.T) {
	s := scheduler.New(scheduler.Options{})
	defer stop(t, s)
	if err := s.Group("core").Every("x", 0, 0, func(context.Context) {}); err == nil {
		t.Fatal("interval 0 accepted")
	}
}

func TestSlots(t *testing.T) {
	slots := scheduler.NewSlots(0)
	if slots.Size() != 1 {
		t.Fatalf("size %d", slots.Size())
	}
	release, err := slots.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := slots.Acquire(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second slot: %v", err)
	}
	release()
	release() // twice gives back one slot only
	r2, err := slots.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel2()
	if _, err := slots.Acquire(ctx2); err == nil {
		t.Fatal("a released twice slot counted twice")
	}
	r2()
	done, cancelDone := context.WithCancel(t.Context())
	cancelDone()
	if _, err := slots.Acquire(done); !errors.Is(err, context.Canceled) {
		t.Fatalf("ended context: %v", err)
	}
}

// orrbyGoroutines counts the goroutines running code of this module,
// leaving out the tests themselves.
func orrbyGoroutines() int {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	n := 0
	for g := range strings.SplitSeq(string(buf), "\n\n") {
		if strings.Contains(g, "orrby/internal/scheduler.(") && !strings.Contains(g, "testing.tRunner") {
			n++
		}
	}
	return n
}
