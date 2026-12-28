package space

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"
)

// WatchState says how well changes made outside Orrby are seen right away.
// Whatever it says, the periodic rescan (RescanEvery) and the check made when
// a folder is listed catch everything in the end.
type WatchState string

// Watch states.
const (
	// WatchOn: every indexed folder is watched.
	WatchOn WatchState = "on"
	// WatchPartial: the inotify limit (fs.inotify.max_user_watches) was
	// reached; the folders past it rely on rescans. Watches counts what is
	// watched.
	WatchPartial WatchState = "partial"
	// WatchUnsupported: a network or FUSE file system (nfs, cifs/smb,
	// fuse.*, 9p, virtiofs...), where inotify only sees the changes made
	// through this machine, not on the server or other clients.
	WatchUnsupported WatchState = "unsupported"
	// WatchOff: not started (pending, offline, error).
	WatchOff WatchState = "off"
)

// WatchDebounce gathers the events of one folder: a copy of 1 000 files
// rescans the folder once, not 1 000 times.
const WatchDebounce = 2 * time.Second

// Watcher watches the folders of one mounted space with fsnotify (one inotify
// watch per folder: inotify is not recursive) and calls changed with the rel
// path of each folder whose entries changed, WatchDebounce after its first
// event. A new folder is watched as soon as it is indexed (Add). An overflow
// of the event queue (IN_Q_OVERFLOW) asks for a full rescan.
//
// fsnotify watches by path and inotify follows a link given as a path: a
// folder swapped for a link would have its target watched. Events only ask
// for scans, and scans go through the root, which refuses what leaves it.
type Watcher struct {
	space   *MountedSpace
	changed func(dirRel string)
	rescan  func()

	debounce time.Duration
	// settleAfter starts the timer of a folder whose files are being
	// written (time.AfterFunc; tests: a clock they move by hand).
	settleAfter func(d time.Duration, f func()) settleTimer
	limit       int // tests: the number of watches the kernel allows; 0: its own
	budget      *watchBudget

	mu      sync.Mutex
	ctx     context.Context //nolint:containedctx // Run's, for the index reads of Moved
	fw      *fsnotify.Watcher
	abs     string
	index   Index
	watched map[string]bool
	want    map[string]bool // added before Run
	timers  map[string]*time.Timer
	quiet   map[string]settleTimer // folders whose files are being written
	state   WatchState
	closed  bool
}

// settleTimer is what settle needs of a timer.
type settleTimer interface {
	Stop() bool
	Reset(d time.Duration) bool
}

// watchBudget is the share of fs.inotify.max_user_watches all the watchers
// of this process may take: half of it. The limit counts per user, and in
// Docker the container's user is a user of the host (uid 1000 is often the
// host's first person, with an IDE and a sync client that watch too).
// Where it lies: half is a guess; what others take is unknown, so the
// kernel can still refuse earlier (ENOSPC, handled as partial too).
type watchBudget struct {
	mu        sync.Mutex
	max, used int // max 0: no cap known
}

var (
	sharedBudget     *watchBudget
	sharedBudgetOnce sync.Once
)

func defaultBudget() *watchBudget {
	sharedBudgetOnce.Do(func() {
		sharedBudget = &watchBudget{max: readMaxUserWatches() / 2}
	})
	return sharedBudget
}

func readMaxUserWatches() int {
	b, err := os.ReadFile("/proc/sys/fs/inotify/max_user_watches")
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func (b *watchBudget) take() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max > 0 && b.used >= b.max {
		return false
	}
	b.used++
	return true
}

func (b *watchBudget) give(n int) {
	b.mu.Lock()
	b.used -= n
	b.mu.Unlock()
}

// NewWatcher returns a watcher of sp. changed gets folders to scan again,
// rescan a full rescan.
func NewWatcher(sp *MountedSpace, changed func(dirRel string), rescan func()) *Watcher {
	return &Watcher{
		space: sp, changed: changed, rescan: rescan, debounce: WatchDebounce, budget: defaultBudget(),
		watched: map[string]bool{}, want: map[string]bool{}, timers: map[string]*time.Timer{},
		quiet: map[string]settleTimer{}, state: WatchOff,
		settleAfter: func(d time.Duration, f func()) settleTimer { return time.AfterFunc(d, f) },
	}
}

// SetIndex gives the watcher the space's index: Moved reads from it the
// folders of a folder renamed outside Orrby, whose watches the rename
// event already dropped.
func (w *Watcher) SetIndex(ix Index) {
	w.mu.Lock()
	w.index = ix
	w.mu.Unlock()
}

// Run watches until ctx ends.
func (w *Watcher) Run(ctx context.Context) error {
	abs := w.space.RootPath()
	if _, network, _, err := fsInfo(abs); err == nil && network {
		w.mu.Lock()
		w.state = WatchUnsupported
		w.mu.Unlock()
		<-ctx.Done()
		return nil
	}
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return err // too many inotify instances: rescans only
	}
	w.mu.Lock()
	w.fw, w.abs, w.state, w.ctx = fw, abs, WatchOn, ctx
	want := w.want
	w.want = nil
	w.mu.Unlock()
	if err := w.Add(""); err != nil {
		_ = fw.Close()
		return err
	}
	for rel := range want {
		_ = w.Add(rel)
	}
	defer func() {
		w.mu.Lock()
		w.closed = true
		for _, t := range w.timers {
			t.Stop()
		}
		for _, t := range w.quiet {
			t.Stop()
		}
		w.budget.give(len(w.watched))
		w.watched = map[string]bool{}
		w.state = WatchOff
		w.mu.Unlock()
		_ = fw.Close()
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-fw.Events:
			if !ok {
				return nil
			}
			w.event(ev)
		case err, ok := <-fw.Errors:
			if !ok {
				return nil
			}
			if errors.Is(err, fsnotify.ErrEventOverflow) && w.rescan != nil {
				w.rescan()
			}
		}
	}
}

// relOf turns an event's path into a rel path; false when it is outside.
func (w *Watcher) relOf(name string) (string, bool) {
	if name == w.abs {
		return "", true
	}
	if !strings.HasPrefix(name, w.abs+"/") {
		return "", false
	}
	return strings.TrimPrefix(name, w.abs+"/"), true
}

func (w *Watcher) event(ev fsnotify.Event) {
	w.mu.Lock()
	rel, ok := w.relOf(ev.Name)
	w.mu.Unlock()
	if !ok {
		return
	}
	if rel == "" {
		// The root itself was removed, moved or unmounted: a full rescan
		// decides (Offline).
		if ev.Has(fsnotify.Remove) || ev.Has(fsnotify.Rename) {
			if w.rescan != nil {
				w.rescan()
			}
		}
		return
	}
	if ev.Op == fsnotify.Write {
		// Only written: a file being copied or a log kept open. Its folder
		// is scanned once the writes have stopped for debounce, not every
		// debounce while they go on (a file written all day would rescan
		// its folder all day). Where it lies: a file written without a
		// pause (a log) never asks; its size shows at the next listing
		// check of a changed folder, rescan or full scan.
		w.settle(parentRel(rel))
		return
	}
	if ev.Has(fsnotify.Remove) || ev.Has(fsnotify.Rename) {
		w.mu.Lock()
		n := 0
		for r := range w.watched {
			if r == rel || strings.HasPrefix(r, rel+"/") {
				delete(w.watched, r)
				n++
			}
		}
		w.budget.give(n)
		w.mu.Unlock()
	}
	w.schedule(parentRel(rel))
}

// settle scans dir once no write came for debounce.
func (w *Watcher) settle(dir string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	if t := w.quiet[dir]; t != nil {
		t.Reset(w.debounce)
		return
	}
	w.quiet[dir] = w.settleAfter(w.debounce, func() {
		w.mu.Lock()
		delete(w.quiet, dir)
		closed := w.closed
		w.mu.Unlock()
		if !closed && w.changed != nil {
			w.changed(dir)
		}
	})
}

// schedule scans dir once, debounce after its first event.
func (w *Watcher) schedule(dir string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.timers[dir] != nil {
		return
	}
	w.timers[dir] = time.AfterFunc(w.debounce, func() {
		w.mu.Lock()
		delete(w.timers, dir)
		closed := w.closed
		w.mu.Unlock()
		if !closed && w.changed != nil {
			w.changed(dir)
		}
	})
}

// Add watches a folder newly indexed. Past the inotify limit the watch is
// partial and the folder relies on rescans.
func (w *Watcher) Add(dirRel string) error {
	if _, err := CleanRel(dirRel); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case w.state == WatchUnsupported || w.closed:
		return nil
	case w.fw == nil:
		if w.want != nil {
			w.want[dirRel] = true
		}
		return nil
	case w.watched[dirRel]:
		return nil
	case w.limit > 0 && len(w.watched) >= w.limit:
		w.state = WatchPartial
		return nil
	case !w.budget.take():
		w.state = WatchPartial // half of fs.inotify.max_user_watches
		return nil
	}
	p := w.abs
	if dirRel != "" {
		p += "/" + dirRel
	}
	if err := w.fw.Add(p); err != nil {
		w.budget.give(1)
		if errors.Is(err, syscall.ENOSPC) {
			w.state = WatchPartial // fs.inotify.max_user_watches
			return nil
		}
		return err
	}
	w.watched[dirRel] = true
	return nil
}

// Moved follows a folder renamed or moved outside Orrby: its watches (its
// own and its subfolders') now answer to the new path. The folders are
// read from the index (SetIndex), already moved by the scan that calls
// this: the rename event dropped them from watched before the scan ran, so
// watched alone would leave them unwatched until the next full scan.
// Without an index, what watched still holds is moved.
func (w *Watcher) Moved(oldRel, newRel string) {
	w.mu.Lock()
	moved := map[string]bool{}
	n := 0
	for r := range w.watched {
		if r == oldRel || strings.HasPrefix(r, oldRel+"/") {
			delete(w.watched, r)
			n++
			moved[newRel+strings.TrimPrefix(r, oldRel)] = true
		}
	}
	w.budget.give(n)
	ix, ctx, fw, abs := w.index, w.ctx, w.fw, w.abs
	w.mu.Unlock()
	if ix != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		for _, d := range indexDirs(ctx, ix, newRel) {
			moved[d] = true
		}
	}
	for r := range moved {
		// The kernel's watch follows the folder's inode; fsnotify still
		// names it by the old path. Dropped, then made again at the new one.
		if fw != nil {
			_ = fw.Remove(abs + "/" + oldRel + strings.TrimPrefix(r, newRel))
		}
		_ = w.Add(r)
	}
}

// indexDirs returns rel and every folder below it, from the index.
func indexDirs(ctx context.Context, ix Index, rel string) []string {
	out := []string{rel}
	for i := 0; i < len(out) && ctx.Err() == nil; i++ {
		children, err := ix.Children(ctx, out[i])
		if err != nil {
			break
		}
		for _, c := range children {
			if c.Dir {
				out = append(out, c.RelPath)
			}
		}
	}
	return out
}

// State says how the watch is going, and how many folders are watched.
func (w *Watcher) State() (WatchState, int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state, len(w.watched)
}
