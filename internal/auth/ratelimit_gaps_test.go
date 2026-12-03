package auth

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"testing"
	"time"
)

// The tests below pin behaviours that mutation testing showed no other test
// notices.

// A key whose window ended and reopened must go to the back of the queue; if
// it stays out of the queue, it stays in the table for ever.
func TestLimiterReopenedKeyIsDroppedLater(t *testing.T) {
	const window = time.Minute
	l, clock := newTestLimiter(2, window, 3)
	start := clock.t
	for _, k := range []string{"a", "b", "c"} {
		l.Hit(k)
		clock.t = clock.t.Add(time.Second)
	}
	clock.t = start.Add(window + 10*time.Second) // all three have ended
	if ok, _ := l.Hit("a"); !ok {                // a reopens, b and c are still in the table
		t.Fatal("a refused after its window ended")
	}
	clock.t = start.Add(3 * window) // a's reopened window has ended too
	l.Hit("fresh")
	if n := l.Len(); n != 1 {
		t.Errorf("Len() = %d, want 1: only fresh is still running", n)
	}
}

// Every expired window leaves the table when a new key arrives, not just one.
func TestLimiterDropsAllExpiredAtOnce(t *testing.T) {
	const window = time.Minute
	const n = 20
	l, clock := newTestLimiter(1, window, n)
	for i := range n {
		l.Hit("k" + strconv.Itoa(i))
		clock.t = clock.t.Add(time.Millisecond)
	}
	if l.Len() != n {
		t.Fatalf("Len() = %d, want %d", l.Len(), n)
	}
	clock.t = clock.t.Add(window)
	l.Hit("fresh")
	if got := l.Len(); got != 1 {
		t.Errorf("Len() = %d, want 1: all %d expired keys should be gone", got, n)
	}
}

// Undo gives the attempt back in the generation it was counted in, not in the
// current one: the current generation keeps what other attempts put there.
func TestSketchUndoInOwnGeneration(t *testing.T) {
	const window = time.Minute
	l := newLimiter(10, window, 0, 1) // no table, one column: no collision to dodge
	now := time.Unix(1_800_000_000, 0)
	l.now = func() time.Time { return now }

	a, ok, _ := l.Take("k") // generation 1
	if !ok {
		t.Fatal("first attempt refused")
	}
	now = now.Add(window) // generation 2
	if _, ok, _ := l.Take("k"); !ok {
		t.Fatal("second attempt refused")
	}
	a.Undo() // takes the first attempt off generation 1 only
	now = now.Add(window)
	// Generation 2 is now the previous one, and still holds the second attempt.
	if est, _ := l.sketch.estimate("k", now, 10); est != 1 {
		t.Errorf("estimate = %d, want 1: the second attempt was lost", est)
	}
}

// A jump of more than 2 windows clears both generations: attempts older than
// that count for nothing, and those counted after the jump must last a whole
// window.
func TestSketchJumpPastTwoWindows(t *testing.T) {
	const window = time.Minute
	l := newLimiter(10, window, 0, 1)
	now := time.Unix(1_800_000_000, 0)
	l.now = func() time.Time { return now }
	l.Hit("k")
	now = now.Add(5 * window / 2)
	if est, _ := l.sketch.estimate("k", now, 10); est != 0 {
		t.Errorf("estimate after 2.5 windows = %d, want 0", est)
	}
	l.Hit("k")
	now = now.Add(6 * window / 10) // 0.6 window after the second attempt
	if est, _ := l.sketch.estimate("k", now, 10); est != 1 {
		t.Errorf("estimate 0.6 window after an attempt = %d, want 1", est)
	}
}

// The property: whatever the order of attempts, give-backs and clock jumps, a
// key is never admitted more than max net attempts within a sliding window
// (t-window, t], or twice that for a key the table has tracked (the known
// limit of fixed windows: one window can end and the next open within the
// sliding one). The sketch is tiny and the table small, to force collisions
// and overflows.
func TestLimiterNeverUndercountsProperty(t *testing.T) {
	const window = 1000 * time.Nanosecond
	jumps := []time.Duration{
		0, 1, window / 2, window - 1, window, window + 1,
		2*window - 1, 2 * window, 2*window + 1, 3 * window,
	}
	type entry struct {
		at   time.Time
		done bool
	}
	type held struct {
		a *Attempt
		e *entry
	}
	rng := rand.New(rand.NewPCG(42, 7)) //nolint:gosec // seeded on purpose: a repeatable test
	for _, cols := range []int{1, 2, 4, 8} {
		for _, maxAttempts := range []int{1, 2, 3} {
			for _, maxKeys := range []int{0, 1, 3} {
				name := fmt.Sprintf("cols=%d max=%d keys=%d", cols, maxAttempts, maxKeys)
				l := newLimiter(maxAttempts, window, maxKeys, cols)
				now := time.Unix(1_800_000_000, 0)
				l.now = func() time.Time { return now }
				entries := map[string][]*entry{}
				tabled := map[string]bool{}
				var attempts []held
				for step := range 2500 {
					if rng.IntN(3) == 0 {
						now = now.Add(jumps[rng.IntN(len(jumps))])
					}
					if len(attempts) > 0 && rng.IntN(4) == 0 {
						h := attempts[rng.IntN(len(attempts))]
						h.e.done = true // a second call gives nothing back, in the limiter and here
						if rng.IntN(2) == 0 {
							h.a.Undo()
						} else {
							h.a.UndoKeep()
						}
						continue
					}
					k := "k" + strconv.Itoa(rng.IntN(6))
					a, ok, _ := l.Take(k)
					if !ok {
						continue
					}
					if l.keys[k] != nil {
						tabled[k] = true
					}
					e := &entry{at: now}
					net := 1
					list := entries[k]
					for i := len(list) - 1; i >= 0 && list[i].at.After(now.Add(-window)); i-- {
						if !list[i].done {
							net++
						}
					}
					limit := maxAttempts
					if tabled[k] {
						limit = 2 * maxAttempts
					}
					if net > limit {
						t.Fatalf("%s, step %d: %s admitted %d net attempts within a window, limit %d (tabled: %v)",
							name, step, k, net, limit, tabled[k])
					}
					entries[k] = append(list, e)
					attempts = append(attempts, held{a, e})
				}
			}
		}
	}
}
