package space

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 300; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// calls records the folders a watcher asks to scan.
type calls struct {
	mu   sync.Mutex
	dirs []string
}

func (c *calls) add(d string) { c.mu.Lock(); c.dirs = append(c.dirs, d); c.mu.Unlock() }
func (c *calls) count(d string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, x := range c.dirs {
		if x == d {
			n++
		}
	}
	return n
}

func runWatcher(t *testing.T, w *Watcher) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = w.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	waitUntil(t, "the watch", func() bool { st, n := w.State(); return st == WatchOn && n > 0 })
}

// manualTimers is the clock of the test of the writes: the timers of
// settle never fire by themselves, the test fires them. A pause between two
// writes of a slow machine cannot end a quiet period it did not end.
type manualTimers struct {
	mu     sync.Mutex
	timers []*manualTimer
}

type manualTimer struct {
	m      *manualTimers
	f      func()
	resets int
	dead   bool
}

func (m *manualTimers) after(_ time.Duration, f func()) settleTimer {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := &manualTimer{m: m, f: f}
	m.timers = append(m.timers, t)
	return t
}

func (t *manualTimer) Stop() bool { t.m.mu.Lock(); defer t.m.mu.Unlock(); t.dead = true; return true }
func (t *manualTimer) Reset(time.Duration) bool {
	t.m.mu.Lock()
	defer t.m.mu.Unlock()
	t.resets++
	return true
}

func (m *manualTimers) count() int { m.mu.Lock(); defer m.mu.Unlock(); return len(m.timers) }

// fire ends the quiet period of the first timer not stopped.
func (m *manualTimers) fire() {
	m.mu.Lock()
	var f func()
	for _, t := range m.timers {
		if !t.dead {
			t.dead, f = true, t.f
			break
		}
	}
	m.mu.Unlock()
	if f != nil {
		f()
	}
}

// A file written without a pause does not rescan its folder every
// debounce; its folder is scanned once the writes stop. Attributes still
// ask at once. The quiet period is the manual clock above: only the end of
// the writes fires it, whatever the speed of the machine.
func TestWatcherWritesSettle(t *testing.T) {
	f := newMountFixture(t)
	f.write("log.txt", "")
	var c calls
	w := NewWatcher(f.sp, c.add, nil)
	w.debounce = 80 * time.Millisecond
	w.budget = &watchBudget{}
	var clock manualTimers
	w.settleAfter = clock.after
	runWatcher(t, w)
	lf, err := os.OpenFile(f.abs("log.txt"), os.O_WRONLY|os.O_APPEND, 0)
	must(t, err)
	for i := 0; i < 25; i++ {
		_, _ = lf.WriteString("line\n")
		time.Sleep(15 * time.Millisecond)
	}
	_ = lf.Close()
	// The writes gave one quiet period, not one scan per debounce.
	waitUntil(t, "the quiet period of the folder", func() bool { return clock.count() >= 1 })
	// Only a wait that can pass for nothing: the real debounce (that the
	// watcher uses for the other events) goes by several times.
	time.Sleep(3 * w.debounce)
	if n := c.count(""); n != 0 {
		t.Errorf("%d scans before the end of the quiet period (want 0)", n)
	}
	clock.fire()
	waitUntil(t, "the scan after the writes", func() bool { return c.count("") == 1 })
	time.Sleep(200 * time.Millisecond)
	if n := c.count(""); n != 1 {
		t.Errorf("%d scans after the writes, want 1", n)
	}
	must(t, os.Chmod(f.abs("log.txt"), 0o400))
	waitUntil(t, "the scan after chmod", func() bool { return c.count("") == 2 })
}

// The watches of all the spaces share half of max_user_watches.
func TestWatcherBudgetShared(t *testing.T) {
	f := newMountFixture(t)
	for _, d := range []string{"a", "b", "c"} {
		must(t, os.MkdirAll(f.abs(d), 0o750))
	}
	b := &watchBudget{max: 3}
	w1 := NewWatcher(f.sp, nil, nil)
	w1.budget = b
	runWatcher(t, w1)
	must(t, w1.Add("a"))
	must(t, w1.Add("b"))
	if st, n := w1.State(); st != WatchOn || n != 3 {
		t.Fatalf("w1 = %s %d", st, n)
	}
	must(t, w1.Add("c"))
	if st, n := w1.State(); st != WatchPartial || n != 3 {
		t.Errorf("past the budget: %s %d", st, n)
	}
	g := newMountFixture(t)
	w2 := NewWatcher(g.sp, nil, nil)
	w2.budget = b
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = w2.Run(ctx); close(done) }()
	waitUntil(t, "w2 partial", func() bool { st, _ := w2.State(); return st == WatchPartial })
	cancel()
	<-done
	if b.used != 3 {
		t.Errorf("budget used %d after w2 stopped, want 3", b.used)
	}
	if got := defaultBudget().max; got != readMaxUserWatches()/2 {
		t.Errorf("default budget %d", got)
	}
}

// A folder renamed outside Orrby keeps the watches of its whole tree: the
// rename event drops them, the scan's Moved puts them back from the index.
func TestWatcherMovedFromIndex(t *testing.T) {
	f := newMountFixture(t)
	f.write("d/e/g/x.txt", "x")
	f.full()
	var c calls
	w := NewWatcher(f.sp, c.add, nil)
	w.debounce = 50 * time.Millisecond
	w.budget = &watchBudget{}
	w.SetIndex(f.idx)
	f.sc.OnDir = func(rel string) { _ = w.Add(rel) }
	f.sc.OnMoved = w.Moved
	runWatcher(t, w)
	for _, d := range []string{"d", "d/e", "d/e/g"} {
		must(t, w.Add(d))
	}
	must(t, os.Rename(f.abs("d"), f.abs("d2")))
	waitUntil(t, "the rename event", func() bool { _, n := w.State(); return n == 1 })
	must(t, f.sc.ScanDir(f.ctx, ""))
	if _, n := w.State(); n != 4 {
		t.Fatalf("%d folders watched after the move, want 4", n)
	}
	f.write("d2/e/g/new.txt", "n")
	waitUntil(t, "an event in the moved tree", func() bool { return c.count("d2/e/g") > 0 })
	if c.count("d/e/g") != 0 {
		t.Error("an event under the old path")
	}
}

// Events outside the root (a path that only starts like it) are dropped.
func TestWatcherRelOfOutside(t *testing.T) {
	w := NewWatcher(&MountedSpace{}, nil, nil)
	w.abs = "/x/root"
	for name, want := range map[string]string{"/x/root": "", "/x/root/a/b": "a/b"} {
		if got, ok := w.relOf(name); !ok || got != want {
			t.Errorf("relOf(%s) = %q %v", name, got, ok)
		}
	}
	for _, name := range []string{"/x/root2/a", "/x/roo", "/x", "relative"} {
		if _, ok := w.relOf(name); ok {
			t.Errorf("relOf(%s) accepted", name)
		}
	}
	w.event(fsnotify.Event{Name: "/x/root2/a", Op: fsnotify.Create})
	if len(w.timers) != 0 {
		t.Error("an event outside the root scheduled a scan")
	}
	w.event(fsnotify.Event{Name: "/x/root/a", Op: fsnotify.Create})
	if len(w.timers) != 1 {
		t.Error("an event inside the root was dropped")
	}
	w.mu.Lock()
	w.closed = true
	for _, tm := range w.timers {
		tm.Stop()
	}
	w.mu.Unlock()
}
