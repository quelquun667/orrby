package space

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

// ErrNoSuchMount: the space is not a mounted space this manager knows.
var ErrNoSuchMount = errors.New("space: no such mounted space")

// Status is what the API shows of a mounted space (sidebar, explorer,
// Administration > Storage, checkup).
type Status struct {
	SpaceID  int64
	Progress Progress
	Watch    WatchState
	Watches  int
	// RootProblem is set when the root itself is refused (ResolveRoot).
	RootProblem RootReason
}

// Mounts is the server's view of the mounted spaces: the API (builder B)
// only goes through it; Manager implements it. Every method is safe for
// concurrent use.
type Mounts interface {
	// Space returns the open space; ErrOffline, ErrNoSuchMount.
	Space(spaceID int64) (*MountedSpace, error)
	// Status returns where a space stands.
	Status(spaceID int64) (Status, error)
	// Add opens a space just created (setup, Administration) and starts its
	// first scan in the background; it returns before the scan ends.
	Add(ctx context.Context, spaceID int64) error
	// Remove stops watching and scanning a space about to be deleted. The
	// folder and its .trash stay on the disk untouched.
	Remove(spaceID int64) error
	// Rescan starts a full rescan now (the "Rescan" button). confirmEmpty
	// lets a suspect_empty space empty its index.
	Rescan(spaceID int64, confirmEmpty bool) error
	// RescanDir scans one folder now and waits for it (a listing that found
	// the folder changed on the disk). It returns ErrScanBusy at once when
	// a full scan of the space runs.
	RescanDir(ctx context.Context, spaceID int64, dirRel string) error
	// Update applies a changed read_only or show_hidden flag.
	Update(spaceID int64, readOnly, showHidden bool) error
}

// CheckEvery is how often the manager looks at each root (one stat): a
// disk unmounted, a folder removed or put back shows within it, and items
// missing for GoneGrace are removed.
const CheckEvery = 30 * time.Second

// ManagerConfig is what the manager needs from the server.
type ManagerConfig struct {
	DB        *sql.DB
	MountsDir string
	DataDir   string
	Logger    *slog.Logger
	// IndexFor returns the index of one space; NewStoreIndex on DB when nil.
	IndexFor func(spaceID int64) Index
	// RescanEvery is the time between full rescans; RescanEvery when nil.
	RescanEvery func() time.Duration
	// CheckEvery is CheckEvery unless a test changes it.
	CheckEvery time.Duration
}

// Manager runs the mounted spaces of the instance: at start it opens every
// spaces row of type mounted, runs a scan when the last one did not finish,
// starts the watchers and the periodic rescans, with one full scan at a time
// for the whole instance (they compete for the disk and the 6 GB machine).
type Manager struct {
	cfg  ManagerConfig
	q    *store.Queries
	log  *slog.Logger
	full chan struct{} // one full scan at a time

	mu     sync.Mutex
	base   context.Context //nolint:containedctx // the life of the background work
	stop   context.CancelFunc
	mounts map[int64]*mountRun
}

var _ Mounts = (*Manager)(nil)

// NewManager returns a manager; Start opens the spaces.
func NewManager(cfg ManagerConfig) *Manager {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.IndexFor == nil && cfg.DB != nil {
		db := cfg.DB
		cfg.IndexFor = func(id int64) Index { return NewStoreIndex(db, id) }
	}
	if cfg.RescanEvery == nil {
		cfg.RescanEvery = func() time.Duration { return RescanEvery }
	}
	if cfg.CheckEvery <= 0 {
		cfg.CheckEvery = CheckEvery
	}
	base, stop := context.WithCancel(context.Background())
	m := &Manager{
		cfg: cfg, log: cfg.Logger, full: make(chan struct{}, 1),
		base: base, stop: stop, mounts: map[int64]*mountRun{},
	}
	if cfg.DB != nil {
		m.q = store.New(cfg.DB)
	}
	return m
}

// mountRun is one mounted space at work.
type mountRun struct {
	id     int64
	cfg    MountConfig
	index  Index
	row    mountRow
	cancel context.CancelFunc
	done   chan struct{}
	req    chan bool // full rescans asked (confirmEmpty)

	mu      sync.Mutex
	fullRun bool // a full scan runs; changes with state, under mu
	sp      *MountedSpace
	scanner *Scanner
	watcher *Watcher
	watchOn bool
	state   State
	saved   Progress // from the mounts row, until a scan runs
	problem RootReason
	fails   int       // full scans failed in a row (state error)
	retryAt time.Time // the next one, after a failure (RetryDelay)
	marked  time.Time // the last try to give the trash mark (giveMark)
}

// RetryDelay is the wait before a full scan again after fails failures in a
// row: 30 s, then twice as long each time, at most an hour. A scan that
// fails at once on a large tree would otherwise run every CheckEvery.
func RetryDelay(fails int) time.Duration {
	d := 30 * time.Second
	for i := 1; i < fails && d < time.Hour; i++ {
		d *= 2
	}
	return min(d, time.Hour)
}

// Start opens the mounted spaces and runs until ctx ends.
func (m *Manager) Start(ctx context.Context) error {
	if m.q == nil {
		return errors.New("space: the manager has no database")
	}
	rows, err := m.q.ListMounts(ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		m.open(r.Space, r.Mount)
	}
	<-ctx.Done()
	m.Close()
	return nil
}

// Close stops every space and waits for their scans to stop.
func (m *Manager) Close() {
	m.stop()
	m.mu.Lock()
	runs := make([]*mountRun, 0, len(m.mounts))
	for _, r := range m.mounts {
		runs = append(runs, r)
	}
	m.mu.Unlock()
	for _, r := range runs {
		<-r.done
	}
}

func (m *Manager) open(sp store.Space, mt store.Mount) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.mounts[sp.ID]; ok {
		return
	}
	skipped := map[SkipReason]int64{}
	_ = json.Unmarshal([]byte(mt.Skipped), &skipped)
	run := &mountRun{
		id: sp.ID,
		cfg: MountConfig{
			SpaceID: sp.ID, Root: sp.RootPath.String, MountsDir: m.cfg.MountsDir, DataDir: m.cfg.DataDir,
			ReadOnly: sp.ReadOnly, ShowHidden: mt.ShowHidden,
			RootID:    FileID{Dev: uint64(mt.RootDev.Int64), Ino: uint64(mt.RootIno.Int64)}, //nolint:gosec // bits kept as is
			TrashMark: mt.TrashMark.String,
		},
		index: m.cfg.IndexFor(sp.ID),
		row:   mountRow{q: m.q, spaceID: sp.ID},
		done:  make(chan struct{}),
		req:   make(chan bool, 1),
		state: State(mt.State),
		saved: Progress{
			State: State(mt.State), Files: mt.Files, Dirs: mt.Dirs, Bytes: mt.Bytes,
			Skipped: skipped, Error: mt.Error,
			StartedAt: unixOrZero(mt.ScanStartedAt), FinishedAt: unixOrZero(mt.ScanFinishedAt),
		},
	}
	// A scan that never finished (pending, a restart in the middle of one)
	// runs again; a space that was offline or failed is looked at again.
	needFull := run.state != StateReady || !mt.ScanFinishedAt.Valid ||
		mt.ScanStartedAt.Int64 > mt.ScanFinishedAt.Int64
	ctx, cancel := context.WithCancel(m.base)
	run.cancel = cancel
	m.mounts[sp.ID] = run
	go m.loop(ctx, run, needFull)
}

func unixOrZero(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return time.Unix(v.Int64, 0)
}

// attach opens the space when it is not open yet.
func (m *Manager) attach(ctx context.Context, run *mountRun) (*MountedSpace, error) {
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.sp != nil {
		return run.sp, nil
	}
	sp, err := OpenMounted(run.cfg)
	if err != nil {
		var re *RootError
		if errors.As(err, &re) && !errors.Is(err, ErrOffline) {
			run.problem = re.Reason
		}
		return nil, err
	}
	run.problem = ""
	sp.changed = func() { m.ask(run, false) }
	sp.log = m.log.With("space", run.id)
	if h, ok := run.index.(interface {
		Holds(context.Context, string) (bool, error)
	}); ok {
		sp.keeps = h.Holds
	}
	sc := NewScanner(sp, run.index)
	sc.Log = m.log.With("space", run.id)
	sc.OtherRoots = func() []FileID { return m.otherRoots(run.id) }
	var w *Watcher
	w = NewWatcher(sp, func(rel string) {
		scan := sc.ScanDirListed // the watcher may miss where an item went
		if st, _ := w.State(); st == WatchOn {
			scan = sc.ScanDir
		}
		if err := scan(ctx, rel); err != nil && ctx.Err() == nil {
			m.log.Debug("mounted space: folder scan", "space", run.id, "error", err)
		}
		// What went missing is removed once the grace is over, not at the
		// next check.
		time.AfterFunc(GoneGrace+200*time.Millisecond, func() {
			if ctx.Err() == nil {
				_ = sc.FlushGone(ctx)
			}
		})
	}, func() { m.ask(run, false) })
	sc.OnDir = func(rel string) { _ = w.Add(rel) }
	sc.OnMoved = w.Moved
	sc.Save = func(p Progress) {
		m.saveProgress(ctx, run, p)
		m.markAgain(ctx, run, sp)
	}
	w.SetIndex(run.index) // Moved finds the folders of an outside rename in it
	run.sp, run.scanner, run.watcher = sp, sc, w
	return sp, nil
}

func (m *Manager) loop(ctx context.Context, run *mountRun, needFull bool) {
	defer close(run.done)
	if needFull {
		m.fullScan(ctx, run, false)
	} else if sp, err := m.attach(ctx, run); err == nil {
		m.giveMark(ctx, run, sp)
		// No full scan to do it: read the data directory again and remove
		// the purges a crash left aside, once.
		if err := sp.Maintain(ctx); err != nil && ctx.Err() == nil {
			m.log.Warn("mounted space: maintenance at start", "space", run.id, "error", err)
		}
		m.startWatch(ctx, run)
	} else {
		m.fullScan(ctx, run, false) // records offline or the root problem
	}
	every := m.cfg.RescanEvery()
	rescan := time.NewTicker(every)
	check := time.NewTicker(m.cfg.CheckEvery)
	defer rescan.Stop()
	defer check.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case confirm := <-run.req:
			m.fullScan(ctx, run, confirm)
		case <-rescan.C:
			m.fullScan(ctx, run, false)
		case <-check.C:
			m.check(ctx, run)
		}
	}
}

// check looks at the root (one stat): a space offline or in error whose
// folder is back, or a ready one whose folder changed identity, is scanned
// again; items missing for GoneGrace are removed.
func (m *Manager) check(ctx context.Context, run *mountRun) {
	run.mu.Lock()
	sp, sc, st := run.sp, run.scanner, run.state
	run.mu.Unlock()
	if sp == nil || st != StateReady {
		switch st {
		case StateSuspectEmpty: // waits for an admin, or for the indexed folder to come back
			if sc != nil && sc.Probe(ctx) == nil {
				m.fullScan(ctx, run, false)
			}
			return
		case StateError:
			run.mu.Lock()
			wait := time.Now().Before(run.retryAt)
			run.mu.Unlock()
			if wait {
				return
			}
		}
		m.fullScan(ctx, run, false)
		return
	}
	if r, err := sp.openRoot(); err != nil {
		m.fullScan(ctx, run, false)
		return
	} else {
		_ = r.Close()
	}
	m.giveMark(ctx, run, sp) // a save that failed, a space made writable since
	if err := sc.FlushGone(ctx); err != nil && ctx.Err() == nil {
		m.fullScan(ctx, run, false)
	}
}

// ask queues a full rescan (keeping a pending confirmation).
func (m *Manager) ask(run *mountRun, confirmEmpty bool) {
	for {
		select {
		case run.req <- confirmEmpty:
			return
		default:
		}
		select {
		case prev := <-run.req:
			confirmEmpty = confirmEmpty || prev
		default:
		}
	}
}

func (m *Manager) setState(ctx context.Context, run *mountRun, st State, reason string) {
	run.mu.Lock()
	run.state = st
	run.mu.Unlock()
	m.saveState(ctx, run, st, reason)
}

// endFull publishes the state a full scan ends in and clears fullRun under
// the same lock: a caller that sees the new state never sees the scan still
// running (RescanDir answering ErrScanBusy on a ready space).
func (m *Manager) endFull(ctx context.Context, run *mountRun, st State, reason string) {
	run.mu.Lock()
	run.state, run.fullRun = st, false
	run.mu.Unlock()
	if afterFullScan != nil {
		afterFullScan(run.id, st)
	}
	m.saveState(ctx, run, st, reason)
}

// afterFullScan, for tests only, runs once a full scan's end state is
// published, before anything else is saved.
var afterFullScan func(id int64, st State)

func (m *Manager) saveState(ctx context.Context, run *mountRun, st State, reason string) {
	if m.q != nil {
		if err := run.row.state(ctx, st, reason); err != nil && ctx.Err() == nil {
			m.log.Warn("mounted space: saving the state", "space", run.id, "error", err)
		}
	}
}

func (m *Manager) saveProgress(ctx context.Context, run *mountRun, p Progress) {
	if m.q == nil {
		return
	}
	b, _ := json.Marshal(p.Skipped)
	_ = m.q.SaveMountProgress(ctx, store.SaveMountProgressParams{
		Files: p.Files, Dirs: p.Dirs, Bytes: p.Bytes, Skipped: string(b), SpaceID: run.id,
	})
}

// giveMark gives the space its trash mark when it has none
// (MountedSpace.adoptTrash). It runs on the space's loop only, never in a
// request (a trash would otherwise save the mark inside its own write
// transaction), and without run.mu, which requests take: a slow database
// holds neither. A failure is logged; trashing waits for the next check.
func (m *Manager) giveMark(ctx context.Context, run *mountRun, sp *MountedSpace) {
	if err := sp.adoptTrash(ctx, run.row); err != nil && ctx.Err() == nil {
		m.log.Warn("mounted space: the trash mark could not be given; trashing waits for the next check",
			"space", run.id, "error", err)
	}
	run.mu.Lock()
	run.cfg.TrashMark = sp.trashMark() // the space opened again after a detach
	run.marked = time.Now()
	run.mu.Unlock()
}

// markAgain gives the trash mark again (giveMark) while the space has none
// and CheckEvery has passed since the last try, from a full scan, which
// holds the space's loop and so its checks: while it waits for the
// instance's turn (waitTurn; another space's scan may last hours) and at
// each progress save of the scan (Scanner.Save, every ProgressEvery, on the
// loop, where the scan holds no transaction). Without it a give that failed
// as the scan began waited for the scan's end, trashing answering a 500
// "try again" all along.
func (m *Manager) markAgain(ctx context.Context, run *mountRun, sp *MountedSpace) {
	if sp.ReadOnly() || sp.trashMark() != "" {
		return
	}
	run.mu.Lock()
	due := time.Since(run.marked) >= m.cfg.CheckEvery
	run.mu.Unlock()
	if due {
		m.giveMark(ctx, run, sp)
	}
}

// waitTurn waits for the instance's one full scan at a time, giving the
// trash mark again meanwhile (markAgain); false when ctx ends first.
func (m *Manager) waitTurn(ctx context.Context, run *mountRun, sp *MountedSpace) bool {
	tick := time.NewTicker(m.cfg.CheckEvery)
	defer tick.Stop()
	for {
		select {
		case m.full <- struct{}{}:
			return true
		case <-ctx.Done():
			return false
		case <-tick.C:
			m.markAgain(ctx, run, sp)
		}
	}
}

// fullScan runs a full scan of one space, waiting for the instance's turn.
func (m *Manager) fullScan(ctx context.Context, run *mountRun, confirmEmpty bool) {
	sp, err := m.attach(ctx, run)
	if err != nil {
		if errors.Is(err, ErrOffline) {
			m.setState(ctx, run, StateOffline, "")
		} else {
			m.setState(ctx, run, StateError, "root")
		}
		return
	}
	m.giveMark(ctx, run, sp)
	if !m.waitTurn(ctx, run, sp) {
		return
	}
	defer func() { <-m.full }()
	run.mu.Lock()
	run.fullRun, run.state = true, StateScanning
	run.mu.Unlock()
	// Stopped (ctx ended): no end state is published, the row says scanning.
	defer func() {
		run.mu.Lock()
		run.fullRun = false
		run.mu.Unlock()
	}()
	m.saveState(ctx, run, StateScanning, "")
	if m.q != nil {
		_ = run.row.start(ctx, time.Now())
	}
	err = run.scanner.RunFull(ctx, confirmEmpty)
	if ctx.Err() != nil {
		return // stopped: the row says scanning, the next start scans again
	}
	p := run.scanner.Progress()
	if err != nil {
		run.mu.Lock()
		var re *RootError
		if errors.As(err, &re) {
			// The space and its scanner stay: one scanner per space. The
			// next full scan resolves the root again (checkRoot).
			run.problem = re.Reason
		}
		if p.State == StateError {
			run.fails++
			run.retryAt = time.Now().Add(RetryDelay(run.fails))
		}
		run.mu.Unlock()
		m.log.Info("mounted space: scan stopped", "space", run.id, "state", p.State, "error", err)
		// The index's totals (RunFull), not what the stopped scan counted:
		// a restart while offline shows them from the row.
		m.saveProgress(ctx, run, p)
		m.endFull(ctx, run, p.State, p.Error)
		return
	}
	run.mu.Lock()
	run.state, run.problem, run.fails, run.fullRun = StateReady, "", 0, false
	run.mu.Unlock()
	if afterFullScan != nil {
		afterFullScan(run.id, StateReady)
	}
	if m.q != nil {
		files, dirs, bytes := p.Files, p.Dirs, p.Bytes
		if t, ok := run.index.(interface {
			Totals(context.Context) (int64, int64, int64, error)
		}); ok {
			if f, d, b, err := t.Totals(ctx); err == nil {
				files, dirs, bytes = f, d, b
			}
		}
		sk, _ := json.Marshal(p.Skipped)
		id := sp.RootID()
		if err := m.q.FinishMountScan(ctx, store.FinishMountScanParams{
			State: string(StateReady), ScanFinishedAt: nullI64(time.Now().Unix()),
			Files: files, Dirs: dirs, Bytes: bytes, Skipped: string(sk),
			RootDev: idBits(id.Dev), RootIno: idBits(id.Ino), SpaceID: run.id,
		}); err != nil {
			m.log.Warn("mounted space: saving the scan", "space", run.id, "error", err)
		}
	}
	m.startWatch(ctx, run)
}

// startWatch starts the watcher once, with every indexed folder.
func (m *Manager) startWatch(ctx context.Context, run *mountRun) {
	run.mu.Lock()
	if run.watchOn || run.watcher == nil {
		run.mu.Unlock()
		return
	}
	run.watchOn = true
	w := run.watcher
	run.mu.Unlock()
	if d, ok := run.index.(interface {
		Dirs(context.Context) ([]string, error)
	}); ok {
		if dirs, err := d.Dirs(ctx); err == nil {
			for _, rel := range dirs {
				_ = w.Add(rel)
			}
		}
	}
	go func() {
		if err := w.Run(ctx); err != nil {
			m.log.Warn("mounted space: watching", "space", run.id, "error", err)
		}
	}()
}

func (m *Manager) get(id int64) (*mountRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	run, ok := m.mounts[id]
	if !ok {
		return nil, ErrNoSuchMount
	}
	return run, nil
}

// Space returns the open space; ErrOffline while it is offline or its
// root is refused.
func (m *Manager) Space(id int64) (*MountedSpace, error) {
	run, err := m.get(id)
	if err != nil {
		return nil, err
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.sp == nil || run.state == StateOffline || run.problem != "" {
		return nil, ErrOffline
	}
	return run.sp, nil
}

// Status returns where a space stands.
func (m *Manager) Status(id int64) (Status, error) {
	run, err := m.get(id)
	if err != nil {
		return Status{}, err
	}
	run.mu.Lock()
	sc, w := run.scanner, run.watcher
	st := Status{SpaceID: id, Progress: run.saved, Watch: WatchOff, RootProblem: run.problem}
	state := run.state
	run.mu.Unlock()
	if sc != nil && sc.Progress().State != StatePending {
		st.Progress = sc.Progress()
	}
	st.Progress.State = state
	if w != nil {
		st.Watch, st.Watches = w.State()
	}
	return st, nil
}

// Add opens a space and starts its first scan.
func (m *Manager) Add(ctx context.Context, id int64) error {
	if m.q == nil {
		return errors.New("space: the manager has no database")
	}
	sp, err := m.q.GetSpace(ctx, id)
	if err != nil {
		return err
	}
	if sp.Type != string(KindMounted) {
		return ErrNoSuchMount
	}
	mt, err := m.q.GetMount(ctx, id)
	if err != nil {
		return err
	}
	m.open(sp, mt)
	return nil
}

// Remove stops a space and waits for its scan to stop.
func (m *Manager) Remove(id int64) error {
	m.mu.Lock()
	run, ok := m.mounts[id]
	delete(m.mounts, id)
	m.mu.Unlock()
	if !ok {
		return ErrNoSuchMount
	}
	run.cancel()
	<-run.done
	return nil
}

// Rescan starts a full rescan.
func (m *Manager) Rescan(id int64, confirmEmpty bool) error {
	run, err := m.get(id)
	if err != nil {
		return err
	}
	m.ask(run, confirmEmpty)
	return nil
}

// ErrScanBusy: RescanDir did not scan the folder because a full scan of the
// space is running; the folder is not to be taken as up to date.
var ErrScanBusy = errors.New("space: a full scan is running")

// RescanDir scans one folder now and waits for it; it returns ErrScanBusy
// at once while a full scan runs (which may have passed the folder).
func (m *Manager) RescanDir(ctx context.Context, id int64, dirRel string) error {
	run, err := m.get(id)
	if err != nil {
		return err
	}
	// fullRun and state are read together: a full scan clears fullRun
	// under the same lock that publishes its end state.
	run.mu.Lock()
	sc, state, busy := run.scanner, run.state, run.fullRun
	run.mu.Unlock()
	if busy {
		// The full scan may have passed this folder already: the caller
		// must not take it as scanned (ErrScanBusy).
		return ErrScanBusy
	}
	if sc == nil || state == StateOffline {
		return ErrOffline
	}
	return sc.ScanDirListed(ctx, dirRel)
}

// otherRoots returns the root identities of the open mounted spaces but id.
func (m *Manager) otherRoots(id int64) []FileID {
	m.mu.Lock()
	runs := make([]*mountRun, 0, len(m.mounts))
	for rid, r := range m.mounts {
		if rid != id {
			runs = append(runs, r)
		}
	}
	m.mu.Unlock()
	var out []FileID
	for _, r := range runs {
		r.mu.Lock()
		if r.sp != nil {
			if rid := r.sp.RootID(); rid != (FileID{}) {
				out = append(out, rid)
			}
		}
		r.mu.Unlock()
	}
	return out
}

// Update applies changed flags; a changed show_hidden rescans.
func (m *Manager) Update(id int64, readOnly, showHidden bool) error {
	run, err := m.get(id)
	if err != nil {
		return err
	}
	run.mu.Lock()
	hiddenChanged := run.cfg.ShowHidden != showHidden
	run.cfg.ReadOnly, run.cfg.ShowHidden = readOnly, showHidden
	sp := run.sp
	run.mu.Unlock()
	if sp != nil {
		sp.SetFlags(readOnly, showHidden)
	}
	if hiddenChanged {
		m.ask(run, false)
	}
	return nil
}
