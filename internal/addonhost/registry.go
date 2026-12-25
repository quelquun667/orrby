// Package addonhost runs the added addons inside the core: the registry
// starts them at boot (their goose migrations, then Start), mounts their
// API, puts an addon that fails in error without stopping Orrby, and gives
// each one its addon.Host, backed by the database, the access rules, the
// vault and the scheduler.
//
// It is part of the core, not of the contract: addons never import it (the
// import guard of internal/addon keeps them to internal/addon).
package addonhost

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/scheduler"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/tasks"
)

const (
	// ownerPrefix prefixes an addon's id in the scheduler, so that no addon
	// id ("core" is a valid one) can be taken for the core's own tasks.
	ownerPrefix = "addon:"
	// DefaultStartTimeout bounds Start (and Apply and Handler after it): an
	// addon that does not return in time is put in error and Orrby goes on.
	DefaultStartTimeout = 30 * time.Second
	// impactTimeout bounds an addon's own count of its data in the removal
	// dialog (Registry.Impact).
	impactTimeout = 5 * time.Second
	// stopTimeout bounds the stop of an addon put in error: its tasks, then
	// its Stop.
	stopTimeout = 15 * time.Second
	// lastErrorMax bounds the message kept in addons.last_error.
	lastErrorMax = 1000
)

// Core is what the Host needs of the API server (*api.Server): the access
// rules of the file routes, the reading of a file's content, and the
// check that a request comes from Orrby's own pages.
type Core interface {
	NodeLevel(ctx context.Context, userID int64, nodeID string) (store.Node, access.Level, bool, error)
	OpenNode(ctx context.Context, n store.Node) (io.ReadSeekCloser, error)
	SameOrigin(r *http.Request) bool
}

// HeavySlots hands out the heavy-job slots (*scheduler.Slots).
type HeavySlots interface {
	Acquire(ctx context.Context) (release func(), err error)
}

// TaskQueue is the core's task queue (*tasks.Queue), which Host.Tasks
// opens to the addons.
type TaskQueue interface {
	Register(k addon.TaskKind) error
	Enqueue(ctx context.Context, r tasks.Request) (store.Task, error)
	Retire(ctx context.Context, name string) error
	Suspend(ctx context.Context, name string) error
	Room(ctx context.Context, owner int64) (int, error)
}

// Options configure a Registry.
type Options struct {
	DB     *sql.DB
	Logger *slog.Logger
	// Addons are the compiled addons (all.Addons()), in the order
	// Administration shows them, which is also the order they start in.
	Addons    []addon.Addon
	Scheduler *scheduler.Scheduler
	// Slots are shared with the previews (nil: no limit).
	Slots HeavySlots
	// Secrets is the vault (nil: Host.Secrets answers an error).
	Secrets *secrets.Store
	// Tasks is the task queue (nil: Host.Tasks answers an error).
	Tasks TaskQueue
	// Now is the clock of Host.Now (time.Now when nil).
	Now func() time.Time
	// StartTimeout replaces DefaultStartTimeout (tests).
	StartTimeout time.Duration
	// BackupDir receives the database copy Apply takes before adding or
	// erasing an addon (<data>/backups). Empty: Apply refuses those changes.
	BackupDir string
	// DrainTimeout replaces DefaultDrainTimeout (tests).
	DrainTimeout time.Duration
	// Version is Orrby's version: an update of the addons left unfinished
	// is only taken up by the same version (updateChain).
	Version string
	// CoreCopy is the copy the core took before it migrated at this start
	// ("" when it did not): an update of the addons that begins at the same
	// start reuses it instead of copying the same database again.
	CoreCopy string
}

// Registry knows the compiled addons and runs the added ones.
type Registry struct {
	// generatorChecked: sync.generator was compared with
	// calobj.GeneratorVersion in this process (checkGenerator).
	generatorChecked atomic.Bool

	db     *sql.DB
	q      *store.Queries
	logger *slog.Logger
	sched  *scheduler.Scheduler
	slots  HeavySlots
	tasks  TaskQueue
	vault  *secrets.Store
	// hist caches the Reader of the version history (Host.History).
	hist  historyParts
	now   func() time.Time
	start time.Duration
	// backups and drain are Options.BackupDir and the drain timeout.
	backups string
	drain   time.Duration
	// version and coreCopy are Options.Version and Options.CoreCopy.
	version  string
	coreCopy string
	// impact bounds an addon's own count of its data (Manifest.Impact) in
	// the removal dialog: past it the dialog shows the uncounted warning.
	impact time.Duration

	order []*entry
	byID  map[string]*entry
	// unreadable counts the compiled addons left out because their Manifest
	// panicked: their id is unknown, so an added row cannot be tied to them.
	unreadable int
	// late counts the stops waiting for a Start that overran its time.
	late sync.WaitGroup

	// core is set by Boot.
	core Core
	// mu orders the starts and stops of addons (Boot, Apply, an addon put
	// in error, Stop). The routes never take it: they read entry.cur.
	mu sync.Mutex
	// applying is held by the Apply that runs: a second one gets ErrBusy
	// at once instead of waiting.
	applying sync.Mutex
	// closed is set by Stop (under mu): Apply refuses afterwards.
	closed bool
	// stopping is set by Stop before the addons stop: their task kinds
	// are then suspended (their tasks wait for the next start), not
	// retired. Read without mu by the stops of a Start that overran.
	stopping atomic.Bool
}

// entry is one compiled addon.
type entry struct {
	id    string
	addon addon.Addon
	// menu is its manifest's Menu, read once at registration; entries whose
	// path is not under /a/<id> are left out (Validate refuses them too).
	menu []api.AddonMenuEntry
	// forServer is its manifest's ForServer, read once at registration: it
	// has no "Who can use it" (#78).
	forServer bool
	// cur is what its routes see; nil while it is not added.
	cur atomic.Pointer[running]
	// changing is set while Apply adds, removes or erases it (its start,
	// the drain of its requests, its stop): cur then says nothing yet, and
	// the Administration list shows its addons row instead of an error.
	changing atomic.Bool
	// settling is closed once the stop of a start that overran its time has
	// run (nil when there is none); read and set under Registry.mu. Apply
	// neither starts nor erases the addon before then.
	settling chan struct{}
}

// running is an added addon, started or in error.
type running struct {
	state api.AddonState
	// reason says why, in error (cut as addons.last_error is); the page
	// reads it here rather than in the table, written just after.
	reason string
	// migrationFailed: in error at its migrations (Boot then keeps the
	// older copies taken before the addons migrated).
	migrationFailed bool
	// vaultLocked: in error because the secrets store was locked (the
	// error matches secrets.ErrLocked, as the history's Enable answers
	// while it cannot derive its key). Registry.VaultReset starts again
	// only such an addon.
	vaultLocked bool
	// requires is its manifest's Requires (set once started), and
	// requiresAny its RequiresAny.
	requires    []string
	requiresAny []string
	handler     http.Handler // nil without Router, or in error
	// gate counts the requests handler serves, so that a removal lets them
	// finish (nil without handler).
	gate  *gate
	host  *host
	group *scheduler.Group
}

// New returns a registry of the compiled addons; none runs before Boot. An
// addon whose Manifest panics or carries an invalid or duplicate id is left
// out and logged. When its Manifest panics its id is unknown, so an added
// addon of that id cannot be put in error: Boot logs the case, and the addon
// stays "not in this build" (see docs/addons.md).
func New(o Options) *Registry {
	r := &Registry{
		db: o.DB, q: store.New(o.DB), logger: o.Logger, sched: o.Scheduler,
		slots: o.Slots, tasks: o.Tasks, vault: o.Secrets, now: o.Now, start: o.StartTimeout,
		backups: o.BackupDir, drain: o.DrainTimeout, impact: impactTimeout,
		version: o.Version, coreCopy: o.CoreCopy,
		byID: map[string]*entry{},
	}
	if r.drain <= 0 {
		r.drain = DefaultDrainTimeout
	}
	if r.logger == nil {
		r.logger = slog.New(slog.DiscardHandler)
	}
	if r.now == nil {
		r.now = time.Now
	}
	if r.start <= 0 {
		r.start = DefaultStartTimeout
	}
	for _, a := range o.Addons {
		var m addon.Manifest
		if err := safe(r.logger, "manifest", func() error { m = a.Manifest(); return nil }); err != nil {
			r.logger.Error("addon left out: its manifest failed", "error", err.Error())
			r.unreadable++
			continue
		}
		if !addon.IDPattern.MatchString(m.ID) || r.byID[m.ID] != nil {
			r.logger.Error("addon left out: invalid or duplicate id", "addon", m.ID)
			continue
		}
		if slices.Contains(m.Capabilities, addon.CapShares) && !addon.SharesAllowed(m.ID, m) {
			// Host.Shares is for a closed list (calendar, reminders): an
			// addon outside it that asks for shares is a mistake of its
			// build, never granted silently less.
			r.logger.Error("addon left out: it asks for shares, which the core grants to calendar and reminders only", "addon", m.ID)
			continue
		}
		if m.ForServer && servesPeople(a) {
			// Its searches, links or calendar would reach people without
			// any rule (#78).
			r.logger.Error("addon left out: it serves the server (ForServer) but searches, links or syncs for people", "addon", m.ID)
			continue
		}
		e := &entry{id: m.ID, addon: a, menu: menuOf(m), forServer: m.ForServer}
		r.order = append(r.order, e)
		r.byID[m.ID] = e
	}
	return r
}

// servesPeople reports whether a answers people outside its own routes:
// the search (addon.Searcher), the links of a file (addon.LinkTarget) or the
// calendar sync (addon.SyncSource). The access guard (#78) filters those per
// person, so a ForServer addon, which has no rule, may implement none.
func servesPeople(a addon.Addon) bool {
	_, search := a.(addon.Searcher)
	_, link := a.(addon.LinkTarget)
	_, sync := a.(addon.SyncSource)
	return search || link || sync
}

// menuOf is the sidebar entries of m that open one of its own pages.
func menuOf(m addon.Manifest) []api.AddonMenuEntry {
	out := []api.AddonMenuEntry{}
	for _, e := range m.Menu {
		if addon.MenuPathOK(m.ID, e.Path) {
			out = append(out, api.AddonMenuEntry{ID: e.ID, LabelKey: e.LabelKey, Path: e.Path, Icon: e.Icon})
		}
	}
	return out
}

// Boot starts the addons added in the database, in the registry's order:
// for each, its migrations (version table a_<id>_goose_db_version), Start,
// its stored settings (Configurable) and its handler (Router). An addon
// that fails, panics or takes longer than the start timeout is put in error
// (addons.last_error says why) and the others start anyway. Boot returns an
// error only when the addons table cannot be read; Orrby then runs without
// addons.
func (r *Registry) Boot(ctx context.Context, core Core) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.core = core
	rows, err := r.q.ListAddedAddons(ctx)
	if err != nil {
		return fmt.Errorf("addons: list the added addons: %w", err)
	}
	settings := make(map[string]string, len(rows))
	for _, row := range rows {
		if r.byID[row.ID] == nil {
			r.logger.Warn("an added addon is not in this build: it stays added and asleep", "addon", row.ID)
			if r.unreadable > 0 {
				r.logger.Error("it may be a compiled addon whose manifest panics: its id is unknown, so it cannot be put in error",
					"addon", row.ID, "manifests_failed", r.unreadable)
			}
			continue
		}
		settings[row.ID] = row.Settings
	}
	var starting []*entry
	for _, e := range r.order {
		if _, ok := settings[e.id]; ok {
			starting = append(starting, e)
		}
	}
	// One copy before the addons already installed migrate, taken before
	// any of them starts and outside their start timeout (#28).
	prior := r.copyForUpdates(ctx, starting)
	// One directory at a time (owner's decision, 2026-12-15): when the ldap
	// and entra addons are both added (a database edited by hand, or one of
	// another version), the second in the order of all.go stays in error.
	directory := ""
	for _, e := range starting {
		if e.id == "ldap" || e.id == addon.DirectoryKindEntra {
			if directory != "" {
				msg := "one_directory: " + directory + " is added too; one directory at a time"
				r.logger.Error("addon in error: Orrby goes on without it", "addon", e.id, "step", "one_directory", "error", msg)
				e.cur.Store(&running{state: api.AddonInError, reason: cutError(msg)})
				r.recordError(e.id, msg)
				continue
			}
			directory = e.id
		}
		r.startLocked(ctx, e, settings[e.id], prior)
	}
	r.pruneUpdateCopies(ctx, prior, starting)
	return nil
}

// failedRun is an addon put in error by startLocked at step, with err.
func failedRun(step string, err error) *running {
	return &running{state: api.AddonInError, reason: cutError(step + ": " + err.Error()),
		migrationFailed: step == "migrations", vaultLocked: errors.Is(err, secrets.ErrLocked)}
}

// startLocked migrates and starts one addon; r.mu is held. prior is the copy
// of the database taken before (Boot's, or Apply's): an addon already
// installed with a migration pending is not migrated without one.
func (r *Registry) startLocked(ctx context.Context, e *entry, settings string, prior priorCopy) {
	log := r.logger.With("addon", e.id)
	fail := func(step string, err error) {
		msg := step + ": " + err.Error()
		log.Error("addon in error: Orrby goes on without it", "step", step, "error", err.Error())
		e.cur.Store(failedRun(step, err))
		r.recordError(e.id, msg)
	}
	var m addon.Manifest
	if err := safe(log, "manifest", func() error { m = e.addon.Manifest(); return nil }); err != nil {
		fail("manifest", err)
		return
	}
	for _, need := range m.Requires {
		if dep := r.byID[need]; dep == nil || dep.cur.Load() == nil || dep.cur.Load().state != api.AddonRunning {
			fail("requires", fmt.Errorf("%s is not running", need))
			return
		}
	}
	if len(m.RequiresAny) > 0 && !r.anyRunning(m.RequiresAny) {
		fail("requires", fmt.Errorf("none of %s is running", strings.Join(m.RequiresAny, ", ")))
		return
	}
	if err := safe(log, "migrations", func() error { return r.migrate(ctx, e.addon, m, prior) }); err != nil {
		fail("migrations", err)
		return
	}

	group := r.sched.Group(ownerPrefix + e.id)
	h := newHost(r, e.id, group)
	h.loopback = addon.LoopbackAllowed(e.id, m)
	h.directory = addon.DirectoryAllowed(e.id, m)
	h.dirOp = func(op addon.DirectoryOp) bool { return addon.DirectoryOpAllowed(e.id, m, op) }
	h.calsync = addon.CalendarSyncAllowed(e.id, m)
	h.shares = addon.SharesAllowed(e.id, m)
	// stop undoes a start that failed. When the step overran its time its
	// goroutine still runs (pending closes when it returns): the Host then
	// refuses new work at once, but Stop is called only after the step
	// returned, so that Stop never overlaps Start, Apply or Handler.
	stop := func(pending <-chan struct{}) {
		run := &running{host: h, group: group}
		if pending == nil {
			r.halt(e, run)
			return
		}
		h.stopped.Store(true)
		r.late.Add(1)
		settled := make(chan struct{})
		e.settling = settled
		go func() {
			defer r.late.Done()
			defer close(settled)
			<-pending
			r.halt(e, run)
		}()
	}
	if pending, err := r.bounded(log, "start", func(ctx context.Context) error { return e.addon.Start(ctx, h) }); err != nil {
		fail("start", err)
		stop(pending)
		return
	}
	if c, ok := e.addon.(addon.Configurable); ok {
		pending, err := r.bounded(log, "settings", func(ctx context.Context) error {
			return c.Apply(ctx, json.RawMessage(settings))
		})
		if err != nil {
			fail("settings", err)
			stop(pending)
			return
		}
	}
	var handler http.Handler
	if rt, ok := e.addon.(addon.Router); ok {
		pending, err := r.bounded(log, "routes", func(context.Context) error { handler = rt.Handler(); return nil })
		if err != nil {
			fail("routes", err)
			stop(pending)
			return
		}
	}
	var g *gate
	if handler != nil {
		g = newGate()
		handler = g.guard(handler)
	}
	e.cur.Store(&running{state: api.AddonRunning, requires: m.Requires, requiresAny: m.RequiresAny,
		handler: handler, gate: g, host: h, group: group})
	r.recordError(e.id, "")
	log.Info("addon started", "version", m.Version)
}

// migrate runs the addon's goose migrations in its own version table, once
// addon.Validate accepted them. A schema newer than the build's migrations
// (an older Orrby on a newer database) is refused, and so is the update of
// an installed addon without the copy prior (priorCopy.guard). The error of
// a migration that fails names that copy.
func (r *Registry) migrate(ctx context.Context, a addon.Addon, m addon.Manifest, prior priorCopy) error {
	p, known, err := provider(r.db, a, m)
	if err != nil || p == nil {
		return err
	}
	current, err := p.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if current > known {
		return fmt.Errorf("schema version %d is newer than this build's %d", current, known)
	}
	if err := prior.guard(current, known); err != nil {
		return err
	}
	if _, err := p.Up(ctx); err != nil {
		return prior.named(fmt.Errorf("migrate from version %d: %w", current, err))
	}
	return nil
}

// bounded runs fn with recover and the start timeout. fn runs in its own
// goroutine so that an addon stuck in Start cannot hold the boot: past the
// timeout it is put in error and the goroutine is left to end on its own.
// pending is then non-nil and closed when fn finally returns; it is nil when
// fn returned in time.
func (r *Registry) bounded(log *slog.Logger, step string, fn func(ctx context.Context) error) (pending <-chan struct{}, err error) {
	return within(context.Background(), r.start, log, step, fn)
}

// within is bounded with its own parent context and time.
func within(parent context.Context, d time.Duration, log *slog.Logger, step string,
	fn func(ctx context.Context) error) (pending <-chan struct{}, err error) {
	ctx, cancel := context.WithTimeout(parent, d)
	defer cancel()
	done := make(chan error, 1)
	fin := make(chan struct{})
	go func() {
		defer close(fin)
		done <- safe(log, step, func() error { return fn(ctx) })
	}()
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case err := <-done:
		return nil, err
	case <-timer.C:
		return fin, fmt.Errorf("did not return within %s", d)
	}
}

// safe runs fn and turns a panic into an error, logged with its stack.
func safe(log *slog.Logger, step string, fn func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			log.Error("addon panicked", "step", step, "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
			err = fmt.Errorf("panic: %v", v)
		}
	}()
	return fn()
}

// halt stops a started addon: its task kinds leave the queue (retired, or
// suspended while Orrby stops; their running tasks stop and clean up while
// the Host still answers), its Host refuses new work, its tasks are
// cancelled and waited for, then its Stop runs (with recover).
func (r *Registry) halt(e *entry, run *running) {
	if run == nil || run.host == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), stopTimeout)
	defer cancel()
	log := r.logger.With("addon", e.id)
	run.host.dropKinds(ctx, r.stopping.Load())
	run.host.stopped.Store(true)
	if err := run.group.Stop(ctx); err != nil {
		log.Error("addon tasks still running after their stop", "error", err.Error())
	}
	if err := safe(log, "stop", func() error { return e.addon.Stop(ctx) }); err != nil {
		log.Error("addon stop failed", "error", err.Error())
	}
}

// recordError writes the addon's last error ("" clears it). A failure to
// write is logged: the addon's state in memory is what the routes use.
func (r *Registry) recordError(id, msg string) {
	msg = cutError(msg)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.q.SetAddonLastError(ctx, store.SetAddonLastErrorParams{
		ID: id, LastError: sql.NullString{String: msg, Valid: msg != ""},
	}); err != nil {
		r.logger.Error("record the addon's last error", "addon", id, "error", err.Error())
	}
}

// cutError bounds an addon's last error to lastErrorMax bytes, cut on a
// character boundary: the page shows it as text.
func cutError(msg string) string {
	if len(msg) <= lastErrorMax {
		return msg
	}
	cut := lastErrorMax
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut]
}

// TooManyPanics is the scheduler's OnTooManyPanics: an addon whose tasks
// panicked too often is put in error and unmounted, its tasks stopped and
// its Stop called, and so are the addons that require it. The core's own
// tasks are only logged by the scheduler.
func (r *Registry) TooManyPanics(owner string) {
	id, ok := strings.CutPrefix(owner, ownerPrefix)
	if !ok {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.byID[id]; e != nil {
		r.failRunningLocked(e, "tasks: too many panics")
	}
}

// failRunningLocked puts a running addon in error: unmounted first (its
// routes answer 503, and a handler fetched before answers 404), then the
// running addons that require it (the last started first), then the
// requests its routes are serving finish (up to the drain timeout), then
// its own tasks and Stop. r.mu is held.
func (r *Registry) failRunningLocked(e *entry, reason string) {
	run := e.cur.Load()
	if run == nil || run.state != api.AddonRunning {
		return
	}
	e.cur.Store(&running{state: api.AddonInError, reason: cutError(reason)})
	run.closeGate()
	r.logger.Error("addon in error", "addon", e.id, "reason", reason)
	r.failDependentsLocked(e, "requires: "+e.id+" is in error")
	r.drainRequests(e, run)
	r.halt(e, run)
	r.recordError(e.id, reason)
}

// failDependentsLocked puts in error the running addons that require e, and
// those whose RequiresAny lists e when no other of that list still runs (e
// no longer does), the last started first; r.mu is held.
func (r *Registry) failDependentsLocked(e *entry, reason string) {
	for i := len(r.order) - 1; i >= 0; i-- {
		d := r.order[i]
		dr := d.cur.Load()
		if dr == nil || dr.state != api.AddonRunning {
			continue
		}
		if slices.Contains(dr.requires, e.id) || slices.Contains(dr.requiresAny, e.id) && !r.anyRunning(dr.requiresAny) {
			r.failRunningLocked(d, reason)
		}
	}
}

// anyRunning reports whether at least one of the addons ids runs.
func (r *Registry) anyRunning(ids []string) bool {
	for _, id := range ids {
		if d := r.byID[id]; d != nil {
			if run := d.cur.Load(); run != nil && run.state == api.AddonRunning {
				return true
			}
		}
	}
	return false
}

// Stop stops the running addons, in the reverse order of their start. The
// app calls it once the HTTP server has stopped, before the scheduler stops.
func (r *Registry) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	r.stopping.Store(true)
	for i := len(r.order) - 1; i >= 0; i-- {
		e := r.order[i]
		run := e.cur.Swap(nil)
		if run != nil && run.state == api.AddonRunning {
			r.halt(e, run)
		}
	}
	// The stops waiting for a Start that overran its time: not forever, a
	// Start stuck for good must not hold the shutdown.
	waited := make(chan struct{})
	go func() { r.late.Wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(stopTimeout):
		r.logger.Error("an addon's Start is still running at shutdown")
	}
}

// Route returns the addon's handler and state (api.AddonRoutes).
func (r *Registry) Route(id string) (http.Handler, api.AddonState) {
	e := r.byID[id]
	if e == nil {
		return nil, api.AddonAbsent
	}
	run := e.cur.Load()
	if run == nil {
		return nil, api.AddonAbsent
	}
	return run.handler, run.state
}

// ForServer reports whether the compiled addon id is marked ForServer
// (api.AddonRoutes); false for an unknown id.
func (r *Registry) ForServer(id string) bool {
	e := r.byID[id]
	return e != nil && e.forServer
}

// Added lists the added addons, running or in error (api.AddonRoutes).
func (r *Registry) Added() []api.AddedAddon {
	out := []api.AddedAddon{}
	for _, e := range r.order {
		if run := e.cur.Load(); run != nil {
			out = append(out, api.AddedAddon{ID: e.id, InError: run.state == api.AddonInError, Menu: e.menu})
		}
	}
	return out
}
