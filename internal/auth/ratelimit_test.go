package auth

import (
	"math/rand/v2"
	"strconv"
	"testing"
	"time"
)

func TestLimiterKeepsRunningWindows(t *testing.T) {
	l, clock := newTestLimiter(2, time.Minute, 3)
	l.Hit("victim")
	l.Hit("victim")
	// A flood of new keys, all within the victim's window.
	for i := range 1000 {
		l.Hit("flood" + strconv.Itoa(i))
		clock.t = clock.t.Add(50 * time.Millisecond)
	}
	if ok, _ := l.Hit("victim"); ok {
		t.Error("the victim got its attempts back after a flood of new keys")
	}
	if _, ok := l.keys["victim"]; !ok {
		t.Error("the victim's running window was forgotten")
	}
	if l.Len() > 3 {
		t.Errorf("Len() = %d, want at most 3", l.Len())
	}
}

// Decision 1 of the review of issue #73: past a full table, each new key has
// a budget of its own (in the sketch), instead of one budget shared by all.
func TestLimiterSketchPerKey(t *testing.T) {
	l, clock := newTestLimiter(2, time.Minute, 2)
	l.Hit("a")
	l.Hit("b")
	clock.t = clock.t.Add(10 * time.Second)
	// The table is full: 100 new keys, 2 attempts each, all allowed.
	for i := range 100 {
		k := "n" + strconv.Itoa(i)
		for j := range 2 {
			if ok, _ := l.Hit(k); !ok {
				t.Fatalf("%s: attempt %d refused, want its own budget", k, j+1)
			}
		}
	}
	// The sketch counts every key at least as high as it is: the 3rd attempt
	// of each is refused, until its attempts leave the sketch (the current
	// generation opened with them and ends in 60s, then stays one window more).
	for i := range 100 {
		if ok, retry := l.Hit("n" + strconv.Itoa(i)); ok || retry != 120*time.Second {
			t.Fatalf("n%d 3rd attempt = %v, %v; want refused for 120s", i, ok, retry)
		}
	}
	if l.Len() != 2 {
		t.Errorf("Len() = %d, want 2", l.Len())
	}
	// The tracked keys keep their own budget.
	if ok, _ := l.Hit("a"); !ok {
		t.Error("a tracked key lost its budget to the sketch")
	}
	if ok, _ := l.Hit("a"); ok {
		t.Error("a 3rd attempt on a was allowed")
	}
}

// The budget of an untracked key opens again once its attempts leave the
// sketch, even though the table stays full of running windows.
func TestLimiterSketchReopens(t *testing.T) {
	l, clock := newTestLimiter(2, time.Minute, 2)
	refresh := func() { // the tracked keys open new windows: the table stays full
		l.Hit("a")
		l.Hit("b")
	}
	refresh()
	l.Hit("x")
	l.Hit("x")
	ok, retry := l.Hit("x")
	if ok {
		t.Fatal("3rd attempt of x allowed")
	}
	clock.t = clock.t.Add(retry - time.Second)
	refresh()
	if ok, _ := l.Hit("x"); ok {
		t.Error("x allowed before its Retry-After")
	}
	clock.t = clock.t.Add(time.Second)
	refresh()
	for i := range 2 {
		if ok, _ := l.Hit("x"); !ok {
			t.Fatalf("x attempt %d refused after its Retry-After", i+1)
		}
	}
	if _, tracked := l.keys["x"]; tracked || l.Len() != 2 {
		t.Errorf("x tracked = %v, Len() = %d; want x in the sketch, 2 tracked keys", tracked, l.Len())
	}
}

// A key is never counted too low, even in a tiny sketch where many keys share
// each cell: within any window, no key gets more than max attempts.
func TestLimiterSketchNeverUndercounts(t *testing.T) {
	const window = time.Minute
	l := newLimiter(3, window, 1, 8)
	start := time.Unix(1_800_000_000, 0)
	now := start
	l.now = func() time.Time { return now }
	l.Hit("tracked")
	rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // seeded on purpose: a repeatable test
	allowed := map[string][]time.Time{}
	for range 20_000 {
		now = now.Add(time.Duration(rng.IntN(100)) * time.Millisecond)
		l.Hit("tracked") // reopens its window: the table stays full
		k := "k" + strconv.Itoa(rng.IntN(300))
		a, ok, _ := l.Take(k)
		if !ok {
			continue
		}
		if rng.IntN(4) == 0 {
			a.Undo()
			continue
		}
		allowed[k] = append(allowed[k], now)
	}
	if now.Sub(start) < 10*window {
		t.Fatalf("the test covers %v, want at least 10 windows", now.Sub(start))
	}
	for k, times := range allowed {
		for i := 3; i < len(times); i++ {
			if times[i].Sub(times[i-3]) < window {
				t.Fatalf("%s: 4 attempts within %v", k, times[i].Sub(times[i-3]))
			}
		}
	}
}

// Decision 2: a key that enters the table starts at what the sketch counted
// for it, so it does not get a 2nd budget in the same window.
func TestLimiterAdmittedAtSketchEstimate(t *testing.T) {
	l, clock := newTestLimiter(3, time.Minute, 1)
	l.Hit("a")
	l.Hit("x")
	l.Hit("x") // x is in the sketch, with 2 attempts
	clock.t = clock.t.Add(time.Second)
	l.Reset("a") // room in the table
	if ok, _ := l.Hit("x"); !ok {
		t.Fatal("x's 3rd attempt refused")
	}
	if b := l.keys["x"]; b == nil || b.count != 3 {
		t.Fatalf("x = %+v; want tracked with 3 attempts", b)
	}
	if ok, _ := l.Hit("x"); ok {
		t.Error("x got a fresh budget when it entered the table")
	}

	// A key the sketch already counts at max stays out of the table.
	l2, _ := newTestLimiter(2, time.Minute, 1)
	l2.Hit("a")
	l2.Hit("y")
	l2.Hit("y")
	l2.Reset("a")
	if ok, retry := l2.Hit("y"); ok || retry != 2*time.Minute {
		t.Errorf("y = %v, %v; want refused for 2m", ok, retry)
	}
	if l2.Len() != 0 {
		t.Errorf("Len() = %d, want 0: a refused key took a place", l2.Len())
	}
}

func TestLimiterExpiredMakeRoom(t *testing.T) {
	l, clock := newTestLimiter(1, time.Minute, 2)
	l.Hit("a")
	clock.t = clock.t.Add(30 * time.Second)
	l.Hit("b")
	clock.t = clock.t.Add(30 * time.Second) // a's window ends, b's runs
	if ok, _ := l.Hit("c"); !ok {
		t.Fatal("c refused")
	}
	if _, ok := l.keys["c"]; !ok {
		t.Error("c went to the sketch although a had expired")
	}
	if _, ok := l.keys["a"]; ok {
		t.Error("a was kept after its window ended")
	}
	if ok, _ := l.Hit("b"); ok {
		t.Error("b was forgotten while its window runs")
	}
	if l.sketch.cells[0] != nil {
		t.Error("the sketch was used although the table had room")
	}
}

func TestLimiterReopenedWindowGoesToBack(t *testing.T) {
	l, clock := newTestLimiter(1, time.Minute, 2)
	start := clock.t
	l.Hit("a")
	clock.t = start.Add(10 * time.Second)
	l.Hit("b")
	clock.t = start.Add(time.Minute) // a's window ends and a new one opens
	if ok, _ := l.Hit("a"); !ok {
		t.Fatal("a refused after its window ended")
	}
	clock.t = start.Add(70 * time.Second) // b's window ends, a's new one runs
	l.Hit("c")
	if _, ok := l.keys["c"]; !ok {
		t.Error("c went to the sketch although b had expired")
	}
	if _, ok := l.keys["b"]; ok {
		t.Error("b was kept after its window ended")
	}
	if ok, _ := l.Hit("a"); ok {
		t.Error("a's reopened window was forgotten")
	}
}

func TestAttemptUndoWindow(t *testing.T) {
	l, clock := newTestLimiter(2, time.Minute, 1)
	old, _, _ := l.Take("k")
	clock.t = clock.t.Add(time.Minute)
	l.Take("k") // a new window
	old.Undo()  // late: must not touch the new window
	if ok, _ := l.Hit("k"); !ok {
		t.Fatal("2nd attempt of the new window refused")
	}
	if ok, _ := l.Hit("k"); ok {
		t.Error("an Undo from the ended window gave an attempt to the new one")
	}

	// Same in the sketch (the table holds k).
	x, ok, _ := l.Take("x")
	if !ok || !x.sketched {
		t.Fatal("x not counted in the sketch")
	}
	x.Undo() // same generation: given back
	if est, _ := l.sketch.estimate("x", clock.t, 2); est != 0 {
		t.Errorf("x's estimate after Undo = %d, want 0", est)
	}
	x, _, _ = l.Take("x")
	clock.t = clock.t.Add(2 * time.Minute) // both generations end
	l.Take("k")                            // k's window reopens: the table stays full
	l.Take("x")                            // counted in a new generation
	x.Undo()
	if est, _ := l.sketch.estimate("x", clock.t, 2); est != 1 {
		t.Errorf("x's estimate = %d, want 1: a late Undo touched the new generation", est)
	}
	var zero Attempt
	zero.Undo()
}

// Decision 4: an Attempt gives its attempt back once.
func TestAttemptUndoOnce(t *testing.T) {
	l, _ := newTestLimiter(3, time.Minute, 1)
	a, _, _ := l.Take("k")
	l.Hit("k")
	l.Hit("k")
	a.Undo()
	a.Undo()
	a.UndoKeep()
	if ok, _ := l.Hit("k"); !ok {
		t.Fatal("the attempt was not given back")
	}
	if ok, _ := l.Hit("k"); ok {
		t.Error("a 2nd Undo of one Attempt gave back a 2nd attempt")
	}

	// Same in the sketch (the table holds k).
	x, _, _ := l.Take("x")
	l.Hit("x")
	l.Hit("x")
	x.Undo()
	x.Undo()
	if ok, _ := l.Hit("x"); !ok {
		t.Fatal("the sketched attempt was not given back")
	}
	if ok, _ := l.Hit("x"); ok {
		t.Error("a 2nd Undo of one sketched Attempt gave back a 2nd attempt")
	}
}

// Decision 3: UndoKeep leaves the key in the table at 0, so its owner keeps
// its place while others fill the table.
func TestAttemptUndoKeep(t *testing.T) {
	l, _ := newTestLimiter(2, time.Minute, 2)
	a, _, _ := l.Take("installer")
	a.UndoKeep()
	if b := l.keys["installer"]; b == nil || b.count != 0 {
		t.Fatalf("installer = %+v; want tracked with 0 attempts", b)
	}
	for i := range 50 { // the flood fills the table, then the sketch
		l.Hit("flood" + strconv.Itoa(i))
	}
	for range 5 {
		a, ok, _ := l.Take("installer")
		if !ok {
			t.Fatal("the installer was refused after the flood")
		}
		a.UndoKeep()
	}
	if _, ok := l.keys["installer"]; !ok {
		t.Error("the installer lost its place in the table")
	}
}

// A cell at its ceiling stays there: Undo must not bring it, and the other
// keys counted in it, below what they hold.
func TestSketchFullCellStaysFull(t *testing.T) {
	s := newSketch(time.Minute, 16)
	now := time.Unix(1_800_000_000, 0)
	var gen uint64
	for range int(cellFull) + 10 {
		s.estimate("k", now, 1<<30)
		gen = s.add("k", now)
	}
	s.remove("k", gen)
	if est, _ := s.estimate("k", now, 1<<30); est != int(cellFull) {
		t.Errorf("estimate = %d, want %d", est, cellFull)
	}
}
