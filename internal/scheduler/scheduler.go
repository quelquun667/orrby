// Package scheduler runs Orrby's background work: the core's periodic tasks
// (expired sessions, unfinished uploads, trash, orphans, previews) and, from
// v0.2, the addons' goroutines. Every goroutine goes through a Group, which
// recovers panics, counts them per owner and stops everything it started.
//
// One rule holds for all of it: a panic never stops Orrby. A panicking
// function is logged with its stack and run again (Go after a backoff, Every
// at its next interval). An owner that panics PanicLimit times within
// PanicWindow is reported once to Options.OnTooManyPanics; the addon
// registry puts the addon in error there, the core only logs it.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
)

// Defaults of Options.
const (
	// DefaultPanicLimit panics within DefaultPanicWindow make an owner
	// "too many" (PLAN §3.3: three panics in 10 minutes).
	DefaultPanicLimit  = 3
	DefaultPanicWindow = 10 * time.Minute
	// A function started with Go that panicked runs again after a backoff
	// that starts at DefaultMinBackoff and doubles up to DefaultMaxBackoff.
	DefaultMinBackoff = time.Second
	DefaultMaxBackoff = time.Minute
)

// ErrStopped is returned by Group.Go and Group.Every once the group (or the
// scheduler) is stopped: nothing was started.
var ErrStopped = errors.New("scheduler: stopped")

// Options configure a Scheduler. Zero values take the defaults.
type Options struct {
	Logger *slog.Logger
	Clock  Clock
	// OnTooManyPanics is called once per group, in its own goroutine, when
	// the group's functions panicked PanicLimit times within PanicWindow.
	// It may stop the group (not the scheduler).
	OnTooManyPanics func(owner string)
	PanicLimit      int
	PanicWindow     time.Duration
	MinBackoff      time.Duration
	MaxBackoff      time.Duration
}

// Scheduler owns the groups of background goroutines.
type Scheduler struct {
	opts   Options
	logger *slog.Logger
	clock  Clock

	mu      sync.Mutex
	stopped bool
	groups  map[*Group]struct{}
	// callbacks counts the OnTooManyPanics calls still running.
	callbacks sync.WaitGroup
}

// New returns a scheduler with no group.
func New(opts Options) *Scheduler {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Clock == nil {
		opts.Clock = RealClock()
	}
	if opts.PanicLimit <= 0 {
		opts.PanicLimit = DefaultPanicLimit
	}
	if opts.PanicWindow <= 0 {
		opts.PanicWindow = DefaultPanicWindow
	}
	if opts.MinBackoff <= 0 {
		opts.MinBackoff = DefaultMinBackoff
	}
	if opts.MaxBackoff < opts.MinBackoff {
		opts.MaxBackoff = max(DefaultMaxBackoff, opts.MinBackoff)
	}
	return &Scheduler{
		opts: opts, logger: opts.Logger, clock: opts.Clock,
		groups: map[*Group]struct{}{},
	}
}

// Group returns a new group of goroutines owned by owner ("core", or an
// addon id). Its panics are counted apart from any other group's, so an
// addon started again gets a new group with a clean count. After Stop it
// returns a group that is already stopped.
func (s *Scheduler) Group(owner string) *Group {
	ctx, cancel := context.WithCancel(context.Background())
	g := &Group{s: s, owner: owner, ctx: ctx, cancel: cancel,
		logger: s.logger.With("owner", owner)}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		g.stopped = true
		cancel()
		return g
	}
	s.groups[g] = struct{}{}
	return g
}

// Cancel cancels every group's context and refuses new tasks, without
// waiting: the tasks end at their next check of their context. The app
// calls it on the signal, while the HTTP server still drains, so the
// background work stops with the signal as in 0.1; Stop then waits for
// it. Calling it twice, or Stop after it, is fine.
func (s *Scheduler) Cancel() { s.cancelAll() }

// cancelAll marks the scheduler stopped, halts every group and returns them.
func (s *Scheduler) cancelAll() []*Group {
	s.mu.Lock()
	s.stopped = true
	groups := make([]*Group, 0, len(s.groups))
	for g := range s.groups {
		groups = append(groups, g)
	}
	s.mu.Unlock()
	for _, g := range groups {
		g.halt()
	}
	return groups
}

// Stop stops every group and waits for their goroutines and the
// OnTooManyPanics calls, at most until ctx ends. It returns ctx.Err() when
// some are still running then.
func (s *Scheduler) Stop(ctx context.Context) error {
	groups := s.cancelAll()
	var errs []error
	for _, g := range groups {
		if err := g.Stop(ctx); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", g.owner, err))
		}
	}
	if err := waitCtx(ctx, s.callbacks.Wait); err != nil {
		errs = append(errs, fmt.Errorf("panic callbacks: %w", err))
	}
	return errors.Join(errs...)
}

// Group is the goroutines of one owner.
type Group struct {
	s      *Scheduler
	owner  string
	logger *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu      sync.Mutex
	stopped bool
	panics  []time.Time // within the window, oldest first
	tripped bool        // OnTooManyPanics was called
}

// Owner returns the group's owner.
func (g *Group) Owner() string { return g.owner }

// Go runs fn in a goroutine with a context cancelled at Stop. When fn
// panics, the panic is logged and counted, and fn runs again after a
// backoff (1 s, doubling up to 1 min, back to 1 s once a run lasted longer
// than the longest backoff). fn returning normally ends it.
func (g *Group) Go(name string, fn func(ctx context.Context)) error {
	return g.start(func() { g.runGo(name, fn) })
}

// Every runs fn first after first, then every interval after the end of
// the previous run, until Stop. Runs never overlap. A run that panics is
// logged and counted; the next run comes at the next interval.
func (g *Group) Every(name string, first, interval time.Duration, fn func(ctx context.Context)) error {
	if interval <= 0 {
		return fmt.Errorf("scheduler: %s: interval must be positive, got %s", name, interval)
	}
	return g.start(func() { g.runEvery(name, first, interval, fn) })
}

// Stop cancels the group's context and waits for its goroutines, at most
// until ctx ends (then ctx.Err()). Go and Every start nothing afterwards.
func (g *Group) Stop(ctx context.Context) error {
	g.halt()
	g.s.mu.Lock()
	delete(g.s.groups, g)
	g.s.mu.Unlock()
	return waitCtx(ctx, g.wg.Wait)
}

func (g *Group) halt() {
	g.mu.Lock()
	g.stopped = true
	g.mu.Unlock()
	g.cancel()
}

func (g *Group) start(run func()) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return ErrStopped
	}
	g.wg.Go(run)
	return nil
}

func (g *Group) runGo(name string, fn func(ctx context.Context)) {
	backoff := g.s.opts.MinBackoff
	for g.ctx.Err() == nil {
		began := g.s.clock.Now()
		if !g.call(name, fn) {
			return
		}
		if g.s.clock.Now().Sub(began) > g.s.opts.MaxBackoff {
			backoff = g.s.opts.MinBackoff
		}
		g.logger.Warn("background task panicked: starting it again", "task", name, "after", backoff.String())
		if !g.sleep(backoff) {
			return
		}
		backoff = min(2*backoff, g.s.opts.MaxBackoff)
	}
}

func (g *Group) runEvery(name string, first, interval time.Duration, fn func(ctx context.Context)) {
	if !g.sleep(first) {
		return
	}
	for {
		g.call(name, fn)
		if !g.sleep(interval) {
			return
		}
	}
}

// sleep waits d (a timer even for 0, so a stop is seen first) and reports
// whether the group is still running.
func (g *Group) sleep(d time.Duration) bool {
	if g.ctx.Err() != nil {
		return false
	}
	t := g.s.clock.NewTimer(max(d, 0))
	defer t.Stop()
	select {
	case <-g.ctx.Done():
		return false
	case <-t.C():
		return g.ctx.Err() == nil
	}
}

// call runs fn once and reports whether it panicked.
func (g *Group) call(name string, fn func(ctx context.Context)) (panicked bool) {
	defer func() {
		if r := recover(); r != nil {
			panicked = true
			g.logger.Error("background task panicked", "task", name,
				"panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			g.countPanic()
		}
	}()
	fn(g.ctx)
	return false
}

// countPanic records a panic and calls OnTooManyPanics the first time the
// group reaches the limit within the window.
func (g *Group) countPanic() {
	now := g.s.clock.Now()
	g.mu.Lock()
	keep := g.panics[:0]
	for _, at := range g.panics {
		if now.Sub(at) < g.s.opts.PanicWindow {
			keep = append(keep, at)
		}
	}
	g.panics = append(keep, now)
	trip := !g.tripped && len(g.panics) >= g.s.opts.PanicLimit
	if trip {
		g.tripped = true
	}
	g.mu.Unlock()
	if !trip {
		return
	}
	g.logger.Error("too many panics", "panics", g.s.opts.PanicLimit, "within", g.s.opts.PanicWindow.String())
	cb := g.s.opts.OnTooManyPanics
	if cb == nil {
		return
	}
	// Its own goroutine: the callback may stop this group, which waits for
	// the goroutine that is calling it. Not once the scheduler is stopping:
	// Stop is already waiting for the callbacks.
	g.s.mu.Lock()
	defer g.s.mu.Unlock()
	if !g.s.stopped {
		g.s.callbacks.Go(func() { cb(g.owner) })
	}
}

// waitCtx runs wait and returns nil when it returns before ctx ends.
func waitCtx(ctx context.Context, wait func()) error {
	done := make(chan struct{})
	go func() {
		wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
