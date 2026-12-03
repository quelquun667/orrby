// Package schedtest gives the scheduler's tests a clock that moves only
// when the test says so.
package schedtest

import (
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/scheduler"
)

// Clock is a scheduler.Clock that moves only with Advance.
type Clock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*timer
}

type timer struct {
	c      *Clock
	at     time.Time
	ch     chan time.Time
	active bool
}

// NewClock returns a clock at a fixed date.
func NewClock() *Clock {
	return &Clock{now: time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)}
}

// Now returns the clock's time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// NewTimer returns a timer that fires when the clock reaches now+d; at
// once when d <= 0.
func (c *Clock) NewTimer(d time.Duration) scheduler.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &timer{c: c, at: c.now.Add(d), ch: make(chan time.Time, 1), active: true}
	if d <= 0 {
		t.active = false
		t.ch <- c.now
		return t
	}
	c.timers = append(c.timers, t)
	return t
}

func (t *timer) C() <-chan time.Time { return t.ch }

func (t *timer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := t.active
	t.active = false
	return was
}

// Advance moves the clock and fires the timers that are due.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	keep := c.timers[:0]
	for _, t := range c.timers {
		switch {
		case !t.active:
		case !t.at.After(c.now):
			t.active = false
			t.ch <- c.now
		default:
			keep = append(keep, t)
		}
	}
	c.timers = keep
}

// Timers returns the number of timers armed and not fired.
func (c *Clock) Timers() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if t.active {
			n++
		}
	}
	return n
}

// WaitTimers waits until n timers are armed: the goroutines being tested
// are then all waiting for the clock.
func (c *Clock) WaitTimers(tb testing.TB, n int) {
	tb.Helper()
	Eventually(tb, "armed timers", func() bool { return c.Timers() == n })
}

// Eventually fails the test when cond is not true within 5 s.
func Eventually(tb testing.TB, what string, cond func() bool) {
	tb.Helper()
	EventuallyWithin(tb, what, 5*time.Second, cond)
}

// EventuallyWithin fails the test when cond is not true within d. It is for
// a wait that is not what the test checks, such as the start of a server
// on a loaded machine.
func EventuallyWithin(tb testing.TB, what string, d time.Duration, cond func() bool) {
	tb.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			tb.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}
