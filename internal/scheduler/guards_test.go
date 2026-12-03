package scheduler_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
)

// A panic that reaches the limit while Stop is running does not call
// OnTooManyPanics: Stop is already waiting for the callbacks, and an addon
// callback would write after the database closed.
func TestPanicDuringStopDoesNotCallBack(t *testing.T) {
	var calls atomic.Int32
	s := scheduler.New(scheduler.Options{PanicLimit: 1, OnTooManyPanics: func(string) { calls.Add(1) }})
	started := make(chan struct{})
	if err := s.Group("notes").Go("indexer", func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		panic("while stopping")
	}); err != nil {
		t.Fatal(err)
	}
	<-started
	stop(t, s)
	if n := calls.Load(); n != 0 {
		t.Fatalf("OnTooManyPanics called %d times by a panic during Stop", n)
	}
}

// Stop waits for an OnTooManyPanics call still running, and gives up at
// its deadline when the call does not return.
func TestStopWaitsForPanicCallbacks(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var finished atomic.Bool
	s := scheduler.New(scheduler.Options{PanicLimit: 1, OnTooManyPanics: func(string) {
		close(entered)
		<-release
		finished.Store(true)
	}})
	if err := s.Group("notes").Every("index", 0, time.Hour, func(context.Context) { panic("broken") }); err != nil {
		t.Fatal(err)
	}
	<-entered

	// Past its deadline: the error names the callbacks.
	short, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := s.Stop(short); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "panic callbacks") {
		t.Fatalf("Stop with a callback still running: %v", err)
	}

	// Within its deadline: Stop returns only once the callback has.
	stopped := make(chan error, 1)
	go func() { stopped <- s.Stop(context.Background()) }()
	select {
	case err := <-stopped:
		t.Fatalf("Stop returned (%v) while the callback was running", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return after the callback did")
	}
	if !finished.Load() {
		t.Fatal("Stop returned before the callback finished")
	}
}

// After a run longer than the longest backoff, the next restart comes
// after the shortest one again.
func TestGoBackoffResetsAfterALongRun(t *testing.T) {
	clock := schedtest.NewClock()
	s := scheduler.New(scheduler.Options{Clock: clock})
	defer stop(t, s)
	var starts atomic.Int32
	if err := s.Group("core").Go("previews", func(ctx context.Context) {
		n := starts.Add(1)
		if n == 2 {
			clock.Advance(2 * scheduler.DefaultMaxBackoff) // a long run
		}
		if n <= 2 {
			panic("decoder")
		}
		<-ctx.Done()
	}); err != nil {
		t.Fatal(err)
	}
	// Start 1 panics at once: backoff 1 s, the next one would be 2 s.
	schedtest.Eventually(t, "the first start", func() bool { return starts.Load() == 1 })
	clock.WaitTimers(t, 1)
	clock.Advance(scheduler.DefaultMinBackoff)
	// Start 2 lasts longer than the longest backoff, then panics.
	schedtest.Eventually(t, "the second start", func() bool { return starts.Load() == 2 })
	clock.WaitTimers(t, 1)
	clock.Advance(scheduler.DefaultMinBackoff)
	schedtest.Eventually(t, "the third start after the shortest backoff", func() bool { return starts.Load() == 3 })
}

// Cancel cancels the tasks without waiting for them; Stop then waits.
func TestCancelDoesNotWaitAndStopStillDoes(t *testing.T) {
	s := scheduler.New(scheduler.Options{})
	release := make(chan struct{})
	started := make(chan struct{})
	cancelled := make(chan struct{})
	if err := s.Group("core").Go("slow", func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		<-release
	}); err != nil {
		t.Fatal(err)
	}
	<-started
	returned := make(chan struct{})
	go func() { s.Cancel(); close(returned) }()
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("Cancel waited for a task")
	}
	<-cancelled
	if err := s.Group("late").Go("x", func(context.Context) {}); !errors.Is(err, scheduler.ErrStopped) {
		t.Fatalf("a group made after Cancel started a task: %v", err)
	}
	short, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := s.Stop(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop did not wait for the task: %v", err)
	}
	close(release)
	stop(t, s)
}
