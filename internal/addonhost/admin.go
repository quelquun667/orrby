package addonhost

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
)

// Administration > Components (#118) and the local command (#119): the
// registry is the api.AddonAdmin of the API server. The decisions are pure
// functions (CheckChanges, removalImpact), tested without the registry; the
// methods below only feed them and run Apply.

var _ api.AddonAdmin = (*Registry)(nil)

// The message keys of the counts and warnings the core adds to an addon's
// own counts in the removal dialog (web/messages/*.json, #120).
const (
	impactLinks   = "addons_impact_links"
	impactSecrets = "addons_impact_secrets" //nolint:gosec // a message key, not a credential
	// warnRequired: added addons require it; removing it puts them in error.
	warnRequired = "addons_impact_warning_required"
	// warnTasks: it runs background tasks, which stop at the removal.
	warnTasks = "addons_impact_warning_tasks"
	// warnUncounted: its own count failed; the erase still works.
	warnUncounted = "addons_impact_warning_uncounted"
)

// CheckChanges turns the changes of the page (or of the command) into a
// Plan, or refuses them whole before anything changes. known tells whether
// an id is an addon of this build. The checks, in the order of the
// contract (types.ts, ApplyAddonsRequest), each change in turn:
//
//   - no change, or an id listed twice: api.ErrAddonInvalid;
//   - an id not in this build: api.ErrAddonNotFound;
//   - from other than added or removed, an action other than add or
//     remove, data other than keep or erase, data or confirmName with add,
//     confirmName without an erase, an erase without from, addedAt
//     without an erase or not in RFC 3339: api.ErrAddonInvalid;
//
// then, once every change passed, an erase whose confirmName is not exactly
// the addon's id (absent included): api.ErrAddonConfirmMismatch.
func CheckChanges(changes []api.AddonChange, known func(id string) bool) (Plan, error) {
	if len(changes) == 0 {
		return Plan{}, fmt.Errorf("%w: no change", api.ErrAddonInvalid)
	}
	plan := Plan{Changes: make([]Change, 0, len(changes))}
	seen := make(map[string]bool, len(changes))
	for _, c := range changes {
		if seen[c.ID] {
			return Plan{}, fmt.Errorf("%w: %q is listed twice", api.ErrAddonInvalid, c.ID)
		}
		seen[c.ID] = true
		if !known(c.ID) {
			return Plan{}, fmt.Errorf("%w: %q", api.ErrAddonNotFound, c.ID)
		}
		var from string
		if c.From != nil {
			from = *c.From
			if from != api.AddonFromAdded && from != api.AddonFromRemoved {
				return Plan{}, fmt.Errorf("%w: %q: from is added or removed", api.ErrAddonInvalid, c.ID)
			}
		}
		switch c.Action {
		case "add":
			if c.Data != nil || c.ConfirmName != nil {
				return Plan{}, fmt.Errorf("%w: %q: data and confirmName only go with remove", api.ErrAddonInvalid, c.ID)
			}
			if c.AddedAt != nil {
				return Plan{}, fmt.Errorf("%w: %q: addedAt only goes with an erase", api.ErrAddonInvalid, c.ID)
			}
			plan.Changes = append(plan.Changes, Change{ID: c.ID, From: from})
		case "remove":
			erase := false
			if c.Data != nil {
				switch *c.Data {
				case "keep":
				case "erase":
					erase = true
				default:
					return Plan{}, fmt.Errorf("%w: %q: data is keep or erase", api.ErrAddonInvalid, c.ID)
				}
			}
			if !erase && c.ConfirmName != nil {
				return Plan{}, fmt.Errorf("%w: %q: confirmName only goes with an erase", api.ErrAddonInvalid, c.ID)
			}
			// The state the erase was chosen from: without it, an erase
			// chosen on a removed addon would also delete what was created
			// after another admin added it again.
			if erase && c.From == nil {
				return Plan{}, fmt.Errorf("%w: %q: an erase says the state it was chosen from (from)", api.ErrAddonInvalid, c.ID)
			}
			ch := Change{ID: c.ID, Remove: true, Erase: erase, From: from}
			if c.AddedAt != nil {
				if !erase {
					return Plan{}, fmt.Errorf("%w: %q: addedAt only goes with an erase", api.ErrAddonInvalid, c.ID)
				}
				at, err := time.Parse(time.RFC3339, *c.AddedAt)
				if err != nil {
					return Plan{}, fmt.Errorf("%w: %q: addedAt is a date in RFC 3339", api.ErrAddonInvalid, c.ID)
				}
				ch.AddedAt = at.Unix()
			}
			plan.Changes = append(plan.Changes, ch)
		default:
			return Plan{}, fmt.Errorf("%w: %q: action is add or remove", api.ErrAddonInvalid, c.ID)
		}
	}
	for _, c := range changes {
		if c.Data != nil && *c.Data == "erase" && (c.ConfirmName == nil || *c.ConfirmName != c.ID) {
			return Plan{}, fmt.Errorf("%w: %q", api.ErrAddonConfirmMismatch, c.ID)
		}
	}
	return plan, nil
}

// describe writes changes for the log: "add notes, erase sample".
func describe(plan Plan) string {
	parts := make([]string, 0, len(plan.Changes))
	for _, c := range plan.Changes {
		parts = append(parts, verb(c)+" "+c.ID)
	}
	return strings.Join(parts, ", ")
}

// describeResults writes what each change did: "notes added, sample absent
// (unchanged)".
func describeResults(rs []Result) string {
	parts := make([]string, 0, len(rs))
	for _, res := range rs {
		state := map[api.AddonState]string{
			api.AddonRunning: "running", api.AddonInError: "in error", api.AddonAbsent: "absent",
		}[res.State]
		if !res.Changed {
			state += " (unchanged)"
		}
		parts = append(parts, res.ID+" "+state)
	}
	return strings.Join(parts, ", ")
}

// ApplyChanges is api.AddonAdmin.ApplyChanges: CheckChanges, then Apply,
// each request logged with who asked and what, then the Catalog, read
// before another change can run. A second call while one runs is refused
// at once (api.ErrAddonBusy), never queued: two plans never mix. The errors
// that mean nothing changed wrap api.ErrAddonInvalid, api.ErrAddonNotFound,
// api.ErrAddonConfirmMismatch, api.ErrAddonBusy, api.ErrAddonNoData (an
// erase with nothing to erase), api.ErrAddonChanged (a change whose From
// is not the addon's state any more) or api.ErrAddonUnknownTables (an erase
// of an addon whose prefix names tables it does not own); any other error
// may come
// after some changes of the plan ran (the log says which).
func (r *Registry) ApplyChanges(ctx context.Context, actor string, changes []api.AddonChange) ([]api.AddonInfo, error) {
	plan, err := CheckChanges(changes, func(id string) bool { return r.byID[id] != nil })
	if err != nil {
		r.logger.Warn("addon change refused", "by", actor, "error", err.Error())
		return nil, err
	}
	what := describe(plan)
	if !r.applying.TryLock() {
		r.logger.Warn("addon change refused", "by", actor, "changes", what, "error", ErrBusy.Error())
		return nil, fmt.Errorf("%w: %w", api.ErrAddonBusy, ErrBusy)
	}
	defer r.applying.Unlock()
	if err := r.checkOneDirectory(ctx, plan); err != nil {
		r.logger.Warn("addon change refused", "by", actor, "changes", what, "error", err.Error())
		return nil, err
	}
	r.logger.Info("addon change requested", "by", actor, "changes", what)
	out, err := r.applyHeld(ctx, plan)
	if err != nil {
		// Apply refuses these before anything runs.
		if len(out.Results) == 0 {
			switch {
			case errors.Is(err, errSettling):
				err = fmt.Errorf("%w: %w", api.ErrAddonBusy, err)
			case errors.Is(err, ErrNotFound):
				err = fmt.Errorf("%w: %w", api.ErrAddonNotFound, err)
			case errors.Is(err, ErrInvalidPlan):
				err = fmt.Errorf("%w: %w", api.ErrAddonInvalid, err)
			case errors.Is(err, ErrNoData):
				r.logger.Warn("addon change refused", "by", actor, "changes", what, "error", err.Error())
				return nil, fmt.Errorf("%w: %w", api.ErrAddonNoData, err)
			case errors.Is(err, ErrChanged):
				r.logger.Warn("addon change refused", "by", actor, "changes", what, "error", err.Error())
				return nil, fmt.Errorf("%w: %w", api.ErrAddonChanged, err)
			case errors.Is(err, ErrUnknownTables):
				r.logger.Warn("addon change refused", "by", actor, "changes", what, "error", err.Error())
				return nil, fmt.Errorf("%w: %w", api.ErrAddonUnknownTables, err)
			}
		}
		if len(out.Results) == 0 && !errors.Is(err, errNoCopy) {
			r.logger.Error("addon change failed", "by", actor, "changes", what, "error", err.Error())
			return nil, err
		}
		failed := failure(plan, out, err)
		r.logger.Error("addon change failed", "by", actor, "changes", what, "failed", failed.Failed,
			"done", failed.Done, "not_run", failed.NotRun, "backup", out.Backup, "error", err.Error())
		return nil, failed
	}
	r.logger.Info("addon change applied", "by", actor, "changes", what,
		"results", describeResults(out.Results), "backup", out.Backup)
	return r.Catalog(context.WithoutCancel(ctx))
}

// checkOneDirectory refuses plan when, once applied, the ldap and entra
// addons would both be added (addon.TwoDirectories): the addons added now,
// less the plan's removals, plus its additions. Removing one and adding the
// other in one plan is allowed. r.applying is held.
func (r *Registry) checkOneDirectory(ctx context.Context, plan Plan) error {
	rows, err := r.q.ListAddedAddons(ctx)
	if err != nil {
		return fmt.Errorf("addons: list the added addons: %w", err)
	}
	final := map[string]bool{}
	for _, row := range rows {
		final[row.ID] = true
	}
	for _, c := range plan.Changes {
		final[c.ID] = !c.Remove
	}
	ids := make([]string, 0, len(final))
	for id, added := range final {
		if added {
			ids = append(ids, id)
		}
	}
	if addon.TwoDirectories(ids) {
		return fmt.Errorf("%w: %w", api.ErrAddonOneDirectory, ErrTwoDirectories)
	}
	return nil
}

// failure says what an apply that failed did: the change that failed (the
// last result, or the copy of the database when none ran), what the
// changes before it did, and those that did not run.
func failure(plan Plan, out Outcome, err error) *api.AddonChangeFailed {
	f := &api.AddonChangeFailed{Failed: "copy the database first", Backup: out.Backup, Err: err}
	ran := make(map[string]bool, len(out.Results))
	for _, res := range out.Results {
		ran[res.ID] = true
	}
	if n := len(out.Results); n > 0 {
		last := out.Results[n-1].ID
		for _, c := range plan.Changes {
			if c.ID == last {
				f.Failed = verb(c) + " " + c.ID
			}
		}
		f.Done = describeResults(out.Results[:n-1])
	}
	var notRun []string
	for _, c := range plan.Changes {
		if !ran[c.ID] {
			notRun = append(notRun, verb(c)+" "+c.ID)
		}
	}
	f.NotRun = strings.Join(notRun, ", ")
	return f
}

// manifestOf reads an addon's manifest; one that panics answers only its id.
func (r *Registry) manifestOf(e *entry) addon.Manifest {
	m := addon.Manifest{ID: e.id}
	_ = safe(r.logger.With("addon", e.id), "manifest", func() error { m = e.addon.Manifest(); return nil })
	return m
}

// Catalog is api.AddonAdmin.Catalog: every compiled addon, with its addons
// row and what the registry runs. The two are read one after the other
// without waiting for a change that runs (the list never waits): an addon
// that change is starting or stopping is marked Changing, so that the page
// shows its row's state instead of an error.
func (r *Registry) Catalog(ctx context.Context) ([]api.AddonInfo, error) {
	rows, err := r.q.ListAddons(ctx)
	if err != nil {
		return nil, err
	}
	stored := make(map[string]int, len(rows))
	for i, row := range rows {
		stored[row.ID] = i
	}
	manifests := make(map[*entry]addon.Manifest, len(r.order))
	for _, e := range r.order {
		manifests[e] = r.manifestOf(e)
	}
	out := make([]api.AddonInfo, 0, len(r.order))
	for _, e := range r.order {
		m := manifests[e]
		info := api.AddonInfo{
			ID:             e.id,
			NameKey:        cmp.Or(m.NameKey, "addon_"+e.id+"_name"),
			DescriptionKey: cmp.Or(m.DescriptionKey, "addon_"+e.id+"_description"),
			Version:        m.Version,
			MemoryBytes:    m.Idle.MemoryBytes,
			Tasks:          m.Idle.Tasks,
			NeedsTools:     m.NeedsTools,
			ForServer:      e.forServer,
		}
		if i, ok := stored[e.id]; ok {
			info.Stored = rows[i].State
			info.LastError = rows[i].LastError.String
			info.AddedAt = time.Unix(rows[i].AddedAt, 0).UTC()
			// Only an added addon names those that need it (the page's
			// reminder before a removal); the others answer [].
			if info.Stored == "added" {
				info.RequiredBy = r.requiredBy(e, func(d *entry) addon.Manifest { return manifests[d] })
			}
		}
		// changing before cur: once it reads false, cur is the change's end.
		info.Changing = e.changing.Load()
		if run := e.cur.Load(); run != nil {
			info.Live, info.Reason = run.state, run.reason
		}
		out = append(out, info)
	}
	return out, nil
}

// requiredBy lists the addons the registry runs that need e: those whose
// Requires holds its id, and those whose RequiresAny holds it while no other
// of that list runs. Removing e puts them in error. Impact warns of them
// (warnRequired) and Catalog names them (requiredBy); never nil.
func (r *Registry) requiredBy(e *entry, manifest func(*entry) addon.Manifest) []string {
	out := []string{}
	for _, d := range r.order {
		if d == e || d.cur.Load() == nil {
			continue
		}
		dm := manifest(d)
		if slices.Contains(dm.Requires, e.id) || slices.Contains(dm.RequiresAny, e.id) && !r.otherRunning(dm.RequiresAny, e.id) {
			out = append(out, d.id)
		}
	}
	return out
}

// impactFacts is what the database and the registry say of an addon, for
// removalImpact.
type impactFacts struct {
	ID string
	// Counts are the addon's own (Manifest.Impact), nil when it has no
	// table to count.
	Counts []addon.Count
	// Uncounted: its Impact failed.
	Uncounted bool
	// Links and Secrets are its node_links rows and addon.<id>.* secrets.
	Links, Secrets int64
	// RequiredBy lists the added addons that require it, and those whose
	// RequiresAny lists it while no other of that list runs.
	RequiredBy []string
	// Running and Tasks: it runs, with that many background tasks.
	Running bool
	Tasks   int
}

// removalImpact is what the removal dialog shows: what an erase deletes
// (eraseLocked drops the addon's tables, which its own counts cover, its
// node_links rows and its secrets) and what any removal does besides
// (the addons that require it are put in error, its tasks stop). A count
// of zero links or secrets is left out; the addon's own counts are shown
// as it gives them.
func removalImpact(f impactFacts) api.AddonImpact {
	out := api.AddonImpact{ID: f.ID, Counts: []api.AddonImpactCount{}, Warnings: []string{}}
	for _, c := range f.Counts {
		out.Counts = append(out.Counts, api.AddonImpactCount{LabelKey: c.Key, Count: max(c.N, 0)})
	}
	if f.Links > 0 {
		out.Counts = append(out.Counts, api.AddonImpactCount{LabelKey: impactLinks, Count: f.Links})
	}
	if f.Secrets > 0 {
		out.Counts = append(out.Counts, api.AddonImpactCount{LabelKey: impactSecrets, Count: f.Secrets})
	}
	if f.Uncounted {
		out.Warnings = append(out.Warnings, warnUncounted)
	}
	if len(f.RequiredBy) > 0 {
		out.Warnings = append(out.Warnings, warnRequired)
	}
	if f.Running && f.Tasks > 0 {
		out.Warnings = append(out.Warnings, warnTasks)
	}
	return out
}

// Impact is api.AddonAdmin.Impact, for an added addon as for one removed
// with its data kept (its erase from the removed card, #173): what is in the
// database is counted, whatever the addons row says. Everything is read in one read-only
// transaction, so the counts are those of one moment. The addon's own
// Impact runs only when all its tables exist (never added, erased, or a
// migration that failed half way: nothing of its own to count); one that
// fails, panics or does not return within 5 seconds is logged and shown as
// a warning, so the dialog still opens and the erase still works.
func (r *Registry) Impact(ctx context.Context, id string) (api.AddonImpact, error) {
	e := r.byID[id]
	if e == nil {
		return api.AddonImpact{}, fmt.Errorf("%w: %q", api.ErrAddonNotFound, id)
	}
	m := r.manifestOf(e)
	f := impactFacts{ID: id, Tasks: m.Idle.Tasks}
	if run := e.cur.Load(); run != nil && run.state == api.AddonRunning {
		f.Running = true
	}
	f.RequiredBy = r.requiredBy(e, r.manifestOf)
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return api.AddonImpact{}, fmt.Errorf("impact of %s: %w", id, err)
	}
	// pending is set when the addon's count overran its time: the
	// transaction then ends once that count returns, not before.
	var pending <-chan struct{}
	defer func() {
		if pending == nil {
			_ = tx.Rollback()
			return
		}
		go func() { <-pending; _ = tx.Rollback() }()
	}()
	objs, err := schemaObjects(ctx, tx, id)
	if err != nil {
		return api.AddonImpact{}, fmt.Errorf("impact of %s: %w", id, err)
	}
	if f.Links, f.Secrets, err = dataLeft(ctx, tx, id); err != nil {
		return api.AddonImpact{}, fmt.Errorf("impact of %s: %w", id, err)
	}
	state, addedAt, err := storedRow(ctx, tx, id)
	if err != nil {
		return api.AddonImpact{}, fmt.Errorf("impact of %s: %w", id, err)
	}
	// What the command sends with the erase, and its refusal before the
	// name is asked when there is nothing to erase.
	from := fromOf(state)
	noData := !hasData(state, len(objs), e.cur.Load() != nil, f.Links, f.Secrets)
	// The addon's own count comes last and within r.impact, so that one
	// that hangs costs the dialog its counts, not the dialog itself.
	if m.Impact != nil && hasTables(m, objs) {
		log := r.logger.With("addon", id)
		var counts []addon.Count
		pending, err = within(ctx, r.impact, log, "impact", func(ctx context.Context) error {
			var err error
			counts, err = m.Impact(ctx, tx)
			return err
		})
		if err != nil {
			log.Error("the addon's count of its data failed", "error", err.Error())
			f.Uncounted = true
		} else {
			f.Counts = counts
		}
	}
	// What the addon keeps outside its tables (the version history), on
	// the same terms: counted even when it is removed, within r.impact.
	if m.EraseImpact != nil {
		log := r.logger.With("addon", id)
		var counts []addon.Count
		if _, err := within(ctx, r.impact, log, "erase impact", func(ctx context.Context) error {
			var err error
			counts, err = m.EraseImpact(ctx, r.idleHost(id))
			return err
		}); err != nil {
			log.Error("the addon's count of the data it keeps outside its tables failed", "error", err.Error())
			f.Uncounted = true
		} else {
			f.Counts = append(f.Counts, counts...)
		}
	}
	out := removalImpact(f)
	out.From, out.NoData = from, noData
	if state != "" {
		out.AddedAt = time.Unix(addedAt, 0).UTC().Format(time.RFC3339)
	}
	return out, nil
}

// hasTables reports whether every table of the manifest exists.
func hasTables(m addon.Manifest, objs []schemaObject) bool {
	for _, t := range m.Tables {
		if !slices.ContainsFunc(objs, func(o schemaObject) bool {
			return o.typ == "table" && strings.EqualFold(o.name, t.Name)
		}) {
			return false
		}
	}
	return len(m.Tables) > 0
}

// Configurable tells whether id is an addon of this build (known) and
// whether it takes settings (addon.Configurable), for `orrby install
// --config` (#119).
func (r *Registry) Configurable(id string) (known, configurable bool) {
	e := r.byID[id]
	if e == nil {
		return false, false
	}
	_, ok := e.addon.(addon.Configurable)
	return true, ok
}
