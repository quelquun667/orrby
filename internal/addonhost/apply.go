package addonhost

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/inflight"
)

const (
	// DefaultDrainTimeout bounds the wait for the requests an addon's routes
	// are serving when it is removed: past it the addon is stopped anyway.
	DefaultDrainTimeout = 10 * time.Second
	// backupWhat names the copies Apply takes:
	// <data>/backups/orrby-before-addons-<stamp>.db.
	backupWhat = "addons"
	// keepBackups is how many of those copies are kept.
	keepBackups = 5
)

// The errors of Apply. Nothing changed when Apply returns one of them, except
// ErrUnknownTables found again inside the erase transaction (the changes
// before that one in the plan are done, and listed in Outcome.Results).
var (
	// ErrBusy: another Apply is running (409 addon_busy).
	ErrBusy = errors.New("addons: another change is running")
	// ErrNotFound: the plan names an addon that is not in this build (404
	// addon_not_found).
	ErrNotFound = errors.New("addons: no such addon in this build")
	// ErrInvalidPlan: no change, an id listed twice, or an erase that is not
	// a removal (400 bad_request).
	ErrInvalidPlan = errors.New("addons: invalid plan")
	// ErrUnknownTables: the database holds tables (or views, indexes,
	// triggers) named with the addon's prefix that its manifest does not
	// own; erasing would leave them or drop what is not the addon's, so the
	// erase is refused.
	ErrUnknownTables = errors.New("addons: the database holds objects named like the addon's that it does not own")
	// ErrNotReady: Apply ran before Boot or after Stop.
	ErrNotReady = errors.New("addons: the registry is not running")
	// ErrNoData: an erase of an addon that holds nothing in the database
	// (never added, or erased already): no row, no table, no link, no
	// secret (409 addon_no_data).
	ErrNoData = errors.New("addons: nothing to erase: the addon was never added, or its data is erased already")
	// ErrChanged: a change whose From is not the addon's state any more,
	// say an erase chosen on a removed addon added again since (409
	// addon_changed). The whole plan is refused, nothing copied.
	ErrChanged = errors.New("addons: the addon was added or removed since the change was chosen")
	// ErrTwoDirectories: once applied, the plan would leave the ldap and
	// entra addons added together (owner's decision, 2026-12-15: one
	// directory at a time).
	ErrTwoDirectories = errors.New("addons: the ldap and entra addons are never added together")
)

// Change is one change of a Plan.
type Change struct {
	ID string
	// Remove removes the addon; false adds it (or adds it back, with the
	// data a removal kept).
	Remove bool
	// Erase, with Remove, also drops the addon's tables, links, secrets and
	// settings, once the database is copied. The caller checks the typed
	// name first. An addon removed with its data kept is erased the same
	// way (#173); one with nothing to erase is refused (ErrNoData).
	Erase bool
	// From is the addon's state when the change was chosen
	// (api.AddonFromAdded or api.AddonFromRemoved), "" to not check it.
	// CheckChanges requires it with an erase. When it is not the state the
	// database holds once the registry is held, the whole plan is refused
	// (ErrChanged).
	From string
	// AddedAt (an erase with From only) is the addon's added_at when the
	// erase was chosen, in Unix seconds, 0 when it had no row. A row added
	// again since has another added_at (MarkAddonAdded moves it forward),
	// even when its state is From again: the plan is then refused too
	// (ErrChanged), so an erase never deletes what was added meanwhile.
	AddedAt int64
}

// Plan is the changes of one Apply, run in their order.
type Plan struct {
	Changes []Change
}

// Result is what one change did.
type Result struct {
	ID string
	// Changed is false when there was nothing to do: adding a running addon,
	// removing one that is not added. (An erase with nothing to erase is
	// refused: ErrNoData.)
	Changed bool
	// State is the addon's state afterwards: running, in error (it was
	// added but failed to start), or absent (removed or erased).
	State api.AddonState
}

// Outcome is what an Apply did.
type Outcome struct {
	// Backup is the path of the database copy taken first ("" when no
	// change adds or erases).
	Backup string
	// Results follow the order the changes ran in (see Apply), which may
	// differ from the plan's: each one carries its id.
	Results []Result
}

// step is one change once checked against the database.
type step struct {
	c  Change
	e  *entry
	do bool
	m  addon.Manifest // for an erase
}

// Apply runs a plan: the one way the admin API and the local command add
// and remove addons, without restart.
//
// Only one Apply runs at a time: a second one gets ErrBusy at once. The plan
// is checked whole before anything changes (ids, and for an erase the
// addon's schema against sqlite_master). When a change adds or erases, the
// database is copied first (BackupDir); without a copy nothing changes.
// Then, in order (each add moved after the adds, in the same plan, of the
// addons it requires):
//
//   - add: the addons row is marked added and the addon starts as at boot
//     (its migrations, Start, settings, routes); one that fails is in error
//     and the plan goes on, as at boot. Adding an addon in error starts it
//     again the same way (the migrations a failed start applied stay: goose
//     goes on from there); adding a running one does nothing. An addon put
//     in error because one it requires was removed is not started again
//     with it: the plan adds both;
//   - remove: its routes answer 404 at once, the requests they are serving
//     finish (up to the drain timeout), the addons that require it are put
//     in error, its tasks stop and Stop runs, then Manifest.Removed (the
//     history stops recording there, not in Stop); the row is marked removed
//     and its tables, links and settings stay: adding it again brings them
//     back;
//   - erase: the removal, then in one transaction the addon's tables (as
//     Manifest.Owns lists them, compared with sqlite_master first), its
//     node_links, the thumbnails it made (thumbnails.made_by), its
//     addon.<id>.* secrets and its addons row (with its settings) are
//     dropped. An addon removed with its data kept is erased the same way
//     (#173): the removal then only marks its row again. An erase of an
//     addon with nothing in the database (never added, or erased already)
//     refuses the whole plan: ErrNoData.
//
// Once checked, a plan runs to its end even when ctx is cancelled: a
// migration or an erase is never cut in the middle by a client that left.
func (r *Registry) Apply(ctx context.Context, plan Plan) (Outcome, error) {
	if !r.applying.TryLock() {
		return Outcome{}, ErrBusy
	}
	defer r.applying.Unlock()
	return r.applyHeld(ctx, plan)
}

// applyHeld is Apply once r.applying is held: ApplyChanges holds it on to
// list the addons before another change can run.
func (r *Registry) applyHeld(ctx context.Context, plan Plan) (Outcome, error) {
	if err := r.checkPlan(plan); err != nil {
		return Outcome{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.core == nil || r.closed {
		return Outcome{}, ErrNotReady
	}
	// Whether to begin is the request's to say (#329): a plan asked by a
	// request that a change of its account ended (its administrator
	// demoted or disabled in flight, its session closed) changes nothing.
	// The detached context below keeps that answer (inflight.Cause), but
	// not the cancellation: once begun, a plan runs to its end.
	if err := inflight.Cause(ctx); err != nil {
		return Outcome{}, err
	}
	ctx = context.WithoutCancel(ctx)

	plan.Changes = r.ordered(plan)
	steps, needCopy, err := r.prepare(ctx, plan)
	if err != nil {
		return Outcome{}, err
	}
	var out Outcome
	var prior priorCopy
	if needCopy {
		if r.backups == "" {
			return out, fmt.Errorf("%w: no backup directory", errNoCopy)
		}
		backup, first, err := r.applyCopy(ctx, steps)
		if err != nil {
			return out, fmt.Errorf("%w: %w", errNoCopy, err)
		}
		out.Backup, prior = backup, priorCopy{Path: first}
		if testHookAfterCopy != nil {
			testHookAfterCopy()
		}
		// The copy can take a while: the request may have ended meanwhile,
		// and nothing has changed yet.
		if err := inflight.Cause(ctx); err != nil {
			return out, err
		}
	}
	for _, s := range steps {
		res := Result{ID: s.e.id, Changed: s.do}
		if s.do {
			// Each step asks again (#329): stopping an addon can take a
			// while, and a request ended meanwhile goes no further. The
			// steps done stay done.
			if testHookBeforeStep != nil {
				testHookBeforeStep(s.e.id)
			}
			if err := inflight.Cause(ctx); err != nil {
				return out, err
			}
			if err := r.run(ctx, s, prior); err != nil {
				res.State = stateOf(s.e)
				out.Results = append(out.Results, res)
				return out, fmt.Errorf("addons: %s %s: %w", verb(s.c), s.e.id, err)
			}
			r.logger.Info("addon changed", "addon", s.e.id, "change", verb(s.c))
		}
		res.State = stateOf(s.e)
		out.Results = append(out.Results, res)
	}
	// Older copies go once the plan ran to its end and every addon it added
	// runs, never for a plan refused or failed after its copy, nor for an
	// add whose migration failed (startLocked puts it in error and run
	// returns nil): the one just taken stays (#329), and so does the copy
	// taken before an update that has not finished (settleChain).
	first, _ := r.settleChain(ctx)
	if out.Backup != "" && addsRun(steps) {
		if err := db.PruneBefore(r.backups, backupWhat, keepBackups, out.Backup, first); err != nil {
			r.logger.Error("remove the older copies taken before an addon change", "error", err.Error())
		}
	}
	return out, nil
}

// applyCopy copies the database before a plan changes it, as BackupBefore
// named after backupWhat. An add of an addon installed at an older schema
// begins an update of the addons, as Boot's does (copyForUpdates): while
// such an update has not finished, a plan that only adds takes no other
// copy and reuses the first one; a plan that erases always takes its own
// (the data it erases was maybe written since). It returns the copy of the
// plan (Outcome.Backup) and the one a migration that fails names (prior):
// the first copy of the update when there is one. r.mu is held.
func (r *Registry) applyCopy(ctx context.Context, steps []step) (backup, prior string, err error) {
	var vs []schemaVersion
	erase := false
	for _, s := range steps {
		switch {
		case s.do && !s.c.Remove:
			// One that cannot be read fails the same way in migrate.
			if v, err := r.readVersion(ctx, s.e); err == nil {
				vs = append(vs, v)
			}
		case s.do && s.c.Erase:
			erase = true
		}
	}
	awaiting := len(awaitingCopy(vs)) > 0
	if awaiting {
		if prior, err = r.reuseChain(ctx, vs); err != nil {
			return "", "", err
		}
	}
	if prior != "" {
		if !erase {
			r.logger.Info("reusing the copy taken before this update began: it has not finished", "backup", prior)
			return prior, prior, nil
		}
		backup, err = db.BackupBefore(ctx, r.db, r.backups, backupWhat, r.now(), r.logger)
		return backup, prior, err
	}
	if awaiting {
		backup, err = r.newChain(ctx, vs, backupWhat, "")
		return backup, backup, err
	}
	backup, err = db.BackupBefore(ctx, r.db, r.backups, backupWhat, r.now(), r.logger)
	return backup, backup, err
}

// addsRun says whether every addon the plan added runs.
func addsRun(steps []step) bool {
	for _, s := range steps {
		if s.do && !s.c.Remove && stateOf(s.e) != api.AddonRunning {
			return false
		}
	}
	return true
}

func verb(c Change) string {
	switch {
	case !c.Remove:
		return "add"
	case c.Erase:
		return "erase"
	}
	return "remove"
}

func stateOf(e *entry) api.AddonState {
	if run := e.cur.Load(); run != nil {
		return run.state
	}
	return api.AddonAbsent
}

// checkPlan checks what does not need the database.
func (r *Registry) checkPlan(p Plan) error {
	if len(p.Changes) == 0 {
		return fmt.Errorf("%w: no change", ErrInvalidPlan)
	}
	seen := make(map[string]bool, len(p.Changes))
	for _, c := range p.Changes {
		if seen[c.ID] {
			return fmt.Errorf("%w: %q is listed twice", ErrInvalidPlan, c.ID)
		}
		seen[c.ID] = true
		if c.Erase && !c.Remove {
			return fmt.Errorf("%w: %q: only a removal erases", ErrInvalidPlan, c.ID)
		}
		if r.byID[c.ID] == nil {
			return fmt.Errorf("%w: %q", ErrNotFound, c.ID)
		}
	}
	return nil
}

// ordered returns the plan's changes with each add moved after the adds, in
// the same plan, of the addons it requires (Manifest.Requires and
// RequiresAny: every one of the list the plan adds), so that the
// plan [dep, base] starts base first. The other changes keep their order. A
// cycle is cut where it closes: the addon started before the one it requires
// then fails on its Requires, as at boot. The add of the ldap or the entra
// addon comes after the removal, in the same plan, of the other one (owner's
// decision, 2026-12-15: one directory at a time): if that removal fails, the
// other directory is not started.
func (r *Registry) ordered(p Plan) []Change {
	adds := make(map[string]Change, len(p.Changes))
	removes := make(map[string]Change, len(p.Changes))
	for _, c := range p.Changes {
		if c.Remove {
			removes[c.ID] = c
		} else {
			adds[c.ID] = c
		}
	}
	out := make([]Change, 0, len(p.Changes))
	seen := make(map[string]bool, len(p.Changes))
	var visit func(c Change)
	visit = func(c Change) {
		if seen[c.ID] {
			return
		}
		seen[c.ID] = true
		if !c.Remove {
			if other, ok := otherDirectory(c.ID); ok {
				if d, ok := removes[other]; ok {
					visit(d)
				}
			}
			e := r.byID[c.ID]
			var m addon.Manifest
			// A manifest that panics requires nothing here; its start fails.
			_ = safe(r.logger.With("addon", e.id), "manifest", func() error { m = e.addon.Manifest(); return nil })
			for _, need := range slices.Concat(m.Requires, m.RequiresAny) {
				if d, ok := adds[need]; ok {
					visit(d)
				}
			}
		}
		out = append(out, c)
	}
	for _, c := range p.Changes {
		visit(c)
	}
	return out
}

// otherDirectory is the directory addon that cannot run beside id ("ldap"
// and "entra" are one directory at a time).
func otherDirectory(id string) (string, bool) {
	switch id {
	case "ldap":
		return addon.DirectoryKindEntra, true
	case addon.DirectoryKindEntra:
		return "ldap", true
	}
	return "", false
}

// prepare reads what each change has to do and checks every erase against
// sqlite_master, before anything changes; r.mu is held.
func (r *Registry) prepare(ctx context.Context, p Plan) (steps []step, needCopy bool, err error) {
	for _, c := range p.Changes {
		e := r.byID[c.ID]
		state, addedAt, err := storedRow(ctx, r.db, c.ID)
		if err != nil {
			return nil, false, fmt.Errorf("addons: %w", err)
		}
		s := step{c: c, e: e}
		switch {
		case !c.Remove:
			// An addon in error is started again.
			cur := e.cur.Load()
			s.do = state != "added" || cur == nil || cur.state != api.AddonRunning
			needCopy = needCopy || s.do
		case c.Erase:
			if err := safe(r.logger.With("addon", c.ID), "manifest", func() error { s.m = e.addon.Manifest(); return nil }); err != nil {
				return nil, false, fmt.Errorf("addons: erase %s: read its manifest: %w", c.ID, err)
			}
			objs, err := schemaObjects(ctx, r.db, c.ID)
			if err != nil {
				return nil, false, fmt.Errorf("addons: erase %s: %w", c.ID, err)
			}
			if err := checkOwned(s.m, objs); err != nil {
				return nil, false, fmt.Errorf("addons: erase %s: %w", c.ID, err)
			}
			links, secrets, err := dataLeft(ctx, r.db, c.ID)
			if err != nil {
				return nil, false, fmt.Errorf("addons: erase %s: %w", c.ID, err)
			}
			// Added, removed with its data kept (#173), or something of it
			// left in the database: there is something to erase.
			s.do = hasData(state, len(objs), e.cur.Load() != nil, links, secrets)
			if !s.do {
				return nil, false, fmt.Errorf("%w: %s", ErrNoData, c.ID)
			}
			needCopy = true
		default:
			s.do = state == "added" || e.cur.Load() != nil
		}
		// Read under r.applying and r.mu: no other change can come between
		// this check and the change itself. After the erase's ErrNoData: an
		// erase of what another admin erased since says so.
		if c.From != "" && c.From != fromOf(state) {
			return nil, false, fmt.Errorf("%w: %s %s was chosen with it %s, it is %s now",
				ErrChanged, verb(c), c.ID, c.From, fromOf(state))
		}
		// The same state reached again (added, filled and removed again
		// since): its added_at tells it apart.
		if c.From != "" && c.Erase && c.AddedAt != addedAt {
			return nil, false, fmt.Errorf("%w: %s %s was chosen with it added at %s, it is added at %s now",
				ErrChanged, verb(c), c.ID, unixText(c.AddedAt), unixText(addedAt))
		}
		if s.do && (!c.Remove || c.Erase) && !r.settled(e) {
			return nil, false, fmt.Errorf("addons: %s %s: %w", verb(c), c.ID, errSettling)
		}
		steps = append(steps, s)
	}
	return steps, needCopy, nil
}

// run does one change; r.mu is held. prior is the plan's copy, which an add
// of an addon already installed with a migration pending needs.
func (r *Registry) run(ctx context.Context, s step, prior priorCopy) error {
	s.e.changing.Store(true)
	defer s.e.changing.Store(false)
	if !s.c.Remove {
		return r.addLocked(ctx, s.e, prior)
	}
	if err := r.removeLocked(ctx, s.e); err != nil {
		return err
	}
	if s.c.Erase {
		return r.eraseLocked(ctx, s.e, s.m)
	}
	return nil
}

// errNoCopy: the database could not be copied before a change that adds or
// erases, so nothing changed.
var errNoCopy = errors.New("addons: copy the database first")

// errSettling refuses to start or erase an addon while a Start of it that
// overran its time is still running.
var errSettling = errors.New("its last start has not returned yet; try again in a moment")

// settled reports whether no start of the addon that overran its time is
// still running; r.mu is held.
func (r *Registry) settled(e *entry) bool {
	if e.settling == nil {
		return true
	}
	select {
	case <-e.settling:
		e.settling = nil
		return true
	default:
		return false
	}
}

// addLocked marks the addon added and starts it, or starts it again when it
// is in error (an addon in error holds nothing to stop: it was stopped when
// it was put in error, and settled says its last Start returned); r.mu is
// held.
func (r *Registry) addLocked(ctx context.Context, e *entry, prior priorCopy) error {
	if !r.settled(e) {
		return errSettling
	}
	settings, err := r.q.MarkAddonAdded(ctx, e.id)
	if err != nil {
		return err
	}
	if cur := e.cur.Load(); cur != nil && cur.state == api.AddonRunning {
		return nil // it runs already
	}
	r.startLocked(ctx, e, settings, prior)
	return nil
}

// removeLocked unmounts and stops the addon and marks it removed, its data
// kept; r.mu is held.
func (r *Registry) removeLocked(ctx context.Context, e *entry) error {
	// From here its routes answer 404 to new requests.
	run := e.cur.Swap(nil)
	if run != nil && run.state == api.AddonRunning {
		// Closed before the dependents stop, so that its requests drain
		// while theirs do; each dependent's requests drain before its Stop.
		run.closeGate()
		r.failDependentsLocked(e, "requires: "+e.id+" was removed")
		r.drainRequests(e, run)
		r.halt(e, run)
	}
	// What the addon keeps going while added (the history's recording) ends
	// here, never in Stop: a shutdown or an error must leave it as it is.
	if m := e.addon.Manifest(); m.Removed != nil {
		if err := safe(r.logger.With("addon", e.id), "removed", func() error {
			return m.Removed(ctx, r.idleHost(e.id))
		}); err != nil {
			return fmt.Errorf("end what it keeps going while added: %w", err)
		}
	}
	return r.q.MarkAddonRemoved(ctx, e.id)
}

// closeGate refuses from now on the requests that reach the addon's routes
// through a handler fetched before; the ones in flight go on.
func (run *running) closeGate() {
	if run.gate != nil {
		run.gate.close()
	}
}

// drainRequests closes the addon's gate and waits, up to the drain timeout,
// for the requests its routes are serving.
func (r *Registry) drainRequests(e *entry, run *running) {
	if run.gate == nil {
		return
	}
	timer := time.NewTimer(r.drain)
	defer timer.Stop()
	select {
	case <-run.gate.close():
	case <-timer.C:
		r.logger.Warn("addon stopped while its routes still serve requests: stopping it anyway",
			"addon", e.id, "waited", r.drain.String())
	}
}

// schemaObject is one row of sqlite_master.
type schemaObject struct {
	typ, name, table string
}

// schemaObjects lists the schema objects named with the addon's prefix, or
// built on a table named with it. The prefix is compared with substr, never
// LIKE: "_" is a LIKE wildcard, and a_no_% would match a_notes_items.
func schemaObjects(ctx context.Context, q addon.Querier, id string) ([]schemaObject, error) {
	prefix := addon.TablePrefix(id)
	rows, err := q.QueryContext(ctx, `
		SELECT type, name, tbl_name FROM sqlite_master
		WHERE lower(substr(name, 1, ?1)) = ?2 OR lower(substr(tbl_name, 1, ?1)) = ?2
		ORDER BY name`, len(prefix), prefix)
	if err != nil {
		return nil, fmt.Errorf("read the schema: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []schemaObject
	for rows.Next() {
		var o schemaObject
		if err := rows.Scan(&o.typ, &o.name, &o.table); err != nil {
			return nil, fmt.Errorf("read the schema: %w", err)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the schema: %w", err)
	}
	return out, nil
}

// checkOwned refuses the objects the addon does not own: a table its
// manifest does not list (nor derive, for a shadow table or the goose
// version table), a view, or an index or trigger named with its prefix on a
// table that is not its own.
func checkOwned(m addon.Manifest, objs []schemaObject) error {
	var unknown []string
	for _, o := range objs {
		switch o.typ {
		case "table":
			if !m.Owns(o.name) {
				unknown = append(unknown, o.name)
			}
		case "index", "trigger":
			if !m.Owns(o.table) {
				unknown = append(unknown, o.typ+" "+o.name+" on "+o.table)
			}
		default:
			unknown = append(unknown, o.typ+" "+o.name)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("%w: %s", ErrUnknownTables, strings.Join(unknown, ", "))
	}
	return nil
}

// dataLeft counts the addon's node_links rows and addon.<id>.* secrets: its
// data kept outside its own tables.
func dataLeft(ctx context.Context, q addon.Querier, id string) (links, secrets int64, err error) {
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM node_links WHERE addon_id = ?`, id).Scan(&links); err != nil {
		return 0, 0, fmt.Errorf("count the links: %w", err)
	}
	prefix := secretPrefix(id)
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM secrets WHERE substr(name, 1, ?) = ?`,
		len(prefix), prefix).Scan(&secrets); err != nil {
		return 0, 0, fmt.Errorf("count the secrets: %w", err)
	}
	return links, secrets, nil
}

// storedRow reads the addons row of id: its state and added_at (Unix
// seconds), "" and 0 without row.
func storedRow(ctx context.Context, q addon.Querier, id string) (state string, addedAt int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT state, added_at FROM addons WHERE id = ?`, id).Scan(&state, &addedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("read the state of %s: %w", id, err)
	}
	return state, addedAt, nil
}

// unixText writes an added_at for the log: RFC 3339, or "none" (no row).
func unixText(at int64) string {
	if at == 0 {
		return "none"
	}
	return time.Unix(at, 0).UTC().Format(time.RFC3339)
}

// fromOf names the state of the addons row as api.AddonChange.From does:
// added, or removed for any other (removed with its data kept, or no row).
func fromOf(state string) string {
	if state == "added" {
		return api.AddonFromAdded
	}
	return api.AddonFromRemoved
}

// hasData tells whether an erase has something to do: the addon has a
// row (added, or removed with its data kept), objects in the schema, a
// live instance, links or secrets.
func hasData(state string, objects int, live bool, links, secrets int64) bool {
	return state != "" || objects > 0 || live || links > 0 || secrets > 0
}

// secretPrefix is the prefix of the addon's secrets: addon.<id>.
func secretPrefix(id string) string { return "addon." + id + "." }

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// idleHost is the Host handed to Manifest.Erase and EraseImpact: not
// started, so that only its ID, History, Logger and Now answer; the rest
// answers ErrStopped.
func (r *Registry) idleHost(id string) *host {
	h := newHost(r, id, nil)
	h.stopped.Store(true)
	return h
}

// testHookBeforeErase, set by tests only, runs between the check of the plan
// and the erase transaction (nil: nothing).
var testHookBeforeErase func()

// testHookAfterCopy, set by tests only, runs once the database is copied
// before a plan, before it begins (nil: nothing).
var testHookAfterCopy func()

// testHookBeforeStep, set by tests only, runs before each step of a plan
// that changes something, before the step asks whether its request ended
// (nil: nothing); it gets the addon's id.
var testHookBeforeStep func(id string)

// testHookBeforeBegin, set by tests only, runs in eraseLocked once the data
// kept outside the tables is erased, before the erase transaction begins
// (nil: nothing).
var testHookBeforeBegin func()

// eraseLocked drops the addon's tables, links, secrets and row in one
// transaction, the schema checked again inside it; r.mu is held and the
// addon is stopped.
func (r *Registry) eraseLocked(ctx context.Context, e *entry, m addon.Manifest) (err error) {
	tables := 0 // the addon's tables (FTS shadow tables included), all dropped, for the log
	if !r.settled(e) {
		return errSettling
	}
	if testHookBeforeErase != nil {
		testHookBeforeErase()
	}
	// The addon was stopped meanwhile, which can take a while: a request
	// ended since erases nothing (#329), the data kept outside the tables
	// included. The transaction below asks again under the write lock.
	if err := inflight.Cause(ctx); err != nil {
		return err
	}
	// The data the addon keeps outside its tables (the version history's
	// lines and old contents) goes first, through the core: an error stops
	// the erase before anything else is dropped, and erasing again calls
	// the hook again.
	if m.Erase != nil {
		if err := safe(r.logger.With("addon", e.id), "erase", func() error {
			return m.Erase(ctx, r.idleHost(e.id))
		}); err != nil {
			return fmt.Errorf("erase the data it keeps outside its tables: %w", err)
		}
	}
	if testHookBeforeBegin != nil {
		testHookBeforeBegin()
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	// The write lock is held (BEGIN IMMEDIATE): a demotion or disable of
	// the request's administrator committed before it is seen here, and
	// none commits until the erase is written (#329).
	if err := inflight.Cause(ctx); err != nil {
		return err
	}
	// Foreign keys between the addon's own tables are checked at the
	// commit, once all of them are gone, not at each drop.
	if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
		return err
	}
	objs, err := schemaObjects(ctx, tx, m.ID)
	if err != nil {
		return err
	}
	if err := checkOwned(m, objs); err != nil {
		return err
	}
	for _, o := range objs {
		if o.typ == "table" {
			tables++
		}
	}
	// Virtual tables first: dropping one drops its shadow tables.
	for _, t := range m.Tables {
		if t.Module == "" {
			continue
		}
		for _, o := range objs {
			if o.typ == "table" && strings.EqualFold(o.name, t.Name) {
				if _, err := tx.ExecContext(ctx, `DROP TABLE `+quoteIdent(o.name)); err != nil {
					return fmt.Errorf("drop %s: %w", o.name, err)
				}
			}
		}
	}
	if objs, err = schemaObjects(ctx, tx, m.ID); err != nil {
		return err
	}
	for _, o := range objs {
		if o.typ != "table" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS `+quoteIdent(o.name)); err != nil {
			return fmt.Errorf("drop %s: %w", o.name, err)
		}
	}
	if objs, err = schemaObjects(ctx, tx, m.ID); err != nil {
		return err
	}
	if len(objs) > 0 {
		return fmt.Errorf("%s %s is left after the drop", objs[0].typ, objs[0].name)
	}
	links, err := tx.ExecContext(ctx, `DELETE FROM node_links WHERE addon_id = ?`, e.id)
	if err != nil {
		return fmt.Errorf("delete the links: %w", err)
	}
	// The thumbnails it made (video posters), and only those: the trigger
	// thumbnails_delete_object queues their objects for delete. A file left
	// with no thumbnail shows none.
	if _, err := tx.ExecContext(ctx, `UPDATE nodes SET thumb_state = 'none'
		WHERE thumb_state = 'ready' AND id IN (SELECT node_id FROM thumbnails WHERE made_by = ?)
			AND NOT EXISTS (SELECT 1 FROM thumbnails t WHERE t.node_id = nodes.id AND t.made_by IS NOT ?)`,
		e.id, e.id); err != nil {
		return fmt.Errorf("reset the thumbnail state: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM thumbnails WHERE made_by = ?`, e.id); err != nil {
		return fmt.Errorf("delete the thumbnails: %w", err)
	}
	// Its own objects (Host.Blobs): the trigger addon_blobs_delete_object
	// queues them for delete; they are deleted after the commit.
	objects, err := addonObjects(ctx, tx, e.id)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM addon_blobs WHERE addon_id = ?`, e.id); err != nil {
		return fmt.Errorf("delete the objects: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM addon_blob_saves WHERE addon_id = ?`, e.id); err != nil {
		return fmt.Errorf("forget the saved objects: %w", err)
	}
	prefix := secretPrefix(e.id)
	secrets, err := tx.ExecContext(ctx, `DELETE FROM secrets WHERE substr(name, 1, ?) = ?`, len(prefix), prefix)
	if err != nil {
		return fmt.Errorf("delete the secrets: %w", err)
	}
	// Who may use it (#78) goes too, its entries by cascade: added again, it
	// is open to everyone, as one never added. A removal that keeps the data
	// keeps the rule.
	if _, err := tx.ExecContext(ctx, `DELETE FROM addon_access WHERE addon_id = ?`, e.id); err != nil {
		return fmt.Errorf("delete the access rule: %w", err)
	}
	// What it shared (1.9.0) goes with its data: a component added again
	// shares nothing. A removal that keeps the data keeps the shares.
	if _, err := tx.ExecContext(ctx, `DELETE FROM addon_shares WHERE addon_id = ?`, e.id); err != nil {
		return fmt.Errorf("delete the shares: %w", err)
	}
	// The row holds the addon's settings: they go with it.
	if _, err := tx.ExecContext(ctx, `DELETE FROM addons WHERE id = ?`, e.id); err != nil {
		return fmt.Errorf("delete the addon's row: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if oc, ok := r.core.(objectsCore); ok && len(objects) > 0 {
		oc.DeleteQueuedObjects(ctx, objects)
	}
	nLinks, _ := links.RowsAffected()
	nSecrets, _ := secrets.RowsAffected()
	r.logger.Info("addon data erased", "addon", e.id, "tables", tables, "links", nLinks, "secrets", nSecrets,
		"objects", len(objects))
	return nil
}

// addonObjects lists the object keys of the addon's own objects.
func addonObjects(ctx context.Context, tx *sql.Tx, id string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT object_key FROM addon_blobs WHERE addon_id = ? AND moved = 0`, id)
	if err != nil {
		return nil, fmt.Errorf("list the objects: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// gate counts the requests an addon's routes are serving, so that a removal
// lets them finish before Stop.
type gate struct {
	mu     sync.Mutex
	n      int
	closed bool
	// idle is closed once the gate is closed and no request is left.
	idle chan struct{}
}

func newGate() *gate { return &gate{idle: make(chan struct{})} }

func (g *gate) enter() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return false
	}
	g.n++
	return true
}

func (g *gate) leave() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n--
	if g.closed && g.n == 0 {
		close(g.idle)
	}
}

// close refuses new requests and returns a channel closed once the ones in
// flight are done.
func (g *gate) close() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.closed {
		g.closed = true
		if g.n == 0 {
			close(g.idle)
		}
	}
	return g.idle
}

// guard counts the requests h serves; one that arrives once the gate is
// closed (the addon is being removed) gets 404 addon_not_found, as after.
func (g *gate) guard(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !g.enter() {
			api.WriteAddonNotFound(w)
			return
		}
		defer g.leave()
		h.ServeHTTP(w, req)
	})
}
