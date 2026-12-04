package addonhost

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/pressly/goose/v3"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db"
)

const (
	// updateCopyWhat names the copy Boot takes before the migrations of
	// addons already installed:
	// <data>/backups/orrby-before-component-update-<stamp>.db.
	updateCopyWhat = "component-update"
	// keepUpdateCopies is how many of those copies are kept, as for the
	// core's migrations.
	keepUpdateCopies = 3
)

// schemaVersion is an addon's schema as Boot reads it before migrating.
type schemaVersion struct {
	ID string
	// Current is the version in the database: 0 when the addon was never
	// installed (no version table yet).
	Current int64
	// Known is the build's last migration: 0 without migrations.
	Known int64
}

// awaitingCopy lists, in order, the addons whose migrations wait for a copy
// of the database: already installed (a version in the database) with a
// migration pending. A first install takes no copy (there is nothing of the
// addon to put back), nor does a schema at or past the build's (nothing to
// migrate; a newer one is refused by migrate).
func awaitingCopy(vs []schemaVersion) []string {
	var ids []string
	for _, v := range vs {
		if v.Current > 0 && v.Current < v.Known {
			ids = append(ids, v.ID)
		}
	}
	return ids
}

// priorCopy is the copy of the database taken before the addons migrate:
// Path once taken; Err says why there is none when one was needed.
type priorCopy struct {
	Path string
	Err  error
}

// errNoUpdateCopy: an addon already installed has a migration pending, and
// no copy of the database was taken.
var errNoUpdateCopy = errors.New("no copy of the database was taken")

// guard refuses to migrate an installed addon (schema current) up to known
// without a copy: nothing is migrated then.
func (c priorCopy) guard(current, known int64) error {
	if current <= 0 || current >= known || c.Path != "" {
		return nil
	}
	err := c.Err
	if err == nil {
		err = errNoUpdateCopy
	}
	return fmt.Errorf("copy the database before migrating from version %d to %d: %w; nothing was migrated",
		current, known, err)
}

// named adds the copy to the error of a migration that failed, as the core
// does: it holds the database as it was before.
func (c priorCopy) named(err error) error {
	if c.Path == "" {
		return err
	}
	return fmt.Errorf("%w (the copy taken before this update is %s)", err, c.Path)
}

// copyForUpdates returns the copy the addons to start need before they
// migrate (awaitingCopy), taken outside the start timeout of each: a large
// database must not put an addon in error for being slow. While an update
// has not finished (a migration failed, or one is still pending), it takes
// no other copy: it reuses the first one, taken before any migration of
// that update (updateChain), so a retry never stands for a copy at an
// intermediate version. It is called by Boot before any addon starts; r.mu
// is held. When nothing awaits, it returns the zero priorCopy. When there is
// no copy, Err says why and the addons that await it are put in error by
// migrate (guard); the others start.
func (r *Registry) copyForUpdates(ctx context.Context, starting []*entry) priorCopy {
	vs := make([]schemaVersion, 0, len(starting))
	for _, e := range starting {
		v, err := r.readVersion(ctx, e)
		if err != nil {
			// migrate reads it again and fails the same way, or meets the
			// guard: nothing migrates without a copy.
			r.logger.Warn("read the addon's schema version before the copy", "addon", e.id, "error", err.Error())
			continue
		}
		vs = append(vs, v)
	}
	ids := awaitingCopy(vs)
	if len(ids) == 0 {
		return priorCopy{}
	}
	if r.backups == "" {
		return priorCopy{Err: errors.New("no backup directory")}
	}
	reuse, err := r.reuseChain(ctx, vs)
	if err != nil {
		r.logger.Error("database not copied: the addons that wait for it are not migrated",
			"addons", ids, "error", err.Error())
		return priorCopy{Err: err}
	}
	if reuse != "" {
		r.logger.Info("reusing the copy taken before this update began: it has not finished", "backup", reuse, "addons", ids)
		return priorCopy{Path: reuse}
	}
	path, err := r.newChain(ctx, vs, updateCopyWhat, coreCopyFor(r.backups, r.coreCopy))
	if err != nil {
		r.logger.Error("database not copied: the addons that wait for it are not migrated",
			"addons", ids, "error", err.Error())
		return priorCopy{Err: err}
	}
	r.logger.Info("database copied before the addons migrate", "backup", path, "addons", ids)
	return priorCopy{Path: path}
}

// chainKey is the settings row that names the copy taken before an update of
// the addons began, while that update has not finished.
//
// It lives in the live database, written just after the copy: a copy Boot or
// Apply takes never holds it (newChain drops a row left before copying), so
// it stays the database as it was. Putting that copy back removes the row
// with the rest, and the next update takes a copy of the database as it is
// then; a file beside the copies would outlive the restore and point at a
// copy older than the data written since. The core's copy reused at the
// same start (coreCopyFor) was taken before Boot, and may hold the row an
// earlier update left: it is the database exactly as that Orrby left it, so
// putting it back under that Orrby takes up that update where it was.
//
// Only the same version of Orrby takes the row up, from one start to the
// next (chainFresh): another version, or a start of an Orrby that does not
// know the row (an older release run in between, which may have written
// data the copy lacks), closes it, and a new copy is taken.
const chainKey = db.UpdateCopyKey

// updateChain is the value of chainKey: the copy (a file name in the backup
// directory), and for each addon of the update the schema version it had
// when it joined the update (From: the copy holds it at that version or an
// older one, 0 when it was not installed) and the version the update brings
// it to (To). An update has finished once each addon of it reached its To,
// or was erased (chainDone); a row whose update finished but could not be
// dropped is stale, and never reused for a later update.
//
// Version is the version of Orrby that took or took up the row, and Boot the
// boot counter (db.RecordBoot) of the last start that did: each start of the
// same version that takes it up writes its own, and db.RecordBootOf writes it
// at once, in the transaction that counts the start, so a start that stops
// before Boot does not leave a jump.
type updateChain struct {
	Copy    string           `json:"copy"`
	From    map[string]int64 `json:"from"`
	To      map[string]int64 `json:"to,omitempty"`
	Version string           `json:"version"`
	Boot    int64            `json:"boot"`
}

// chainFresh says whether chain may be taken up by this start (version, boot
// counter): only by the same version of Orrby, at the start that last took
// it up (Apply, after Boot) or at the next one. A row of another version, or
// whose counter moved by more than one (another Orrby started in between,
// one that does not know the row: the copy lacks what it wrote), is closed,
// and the update copies again.
func chainFresh(chain updateChain, ver string, boot int64) bool {
	return chain.Version == ver && (chain.Boot == boot || chain.Boot+1 == boot)
}

// coreCopyFor is the core's copy of this start (core: Options.CoreCopy) when
// an update of the addons beginning now can stand on it, "" otherwise: it
// was taken in backups before any migration of this start, core's or the
// addons', so it holds every addon as the version that ran before left it.
func coreCopyFor(backups, core string) string {
	if core == "" || backups == "" || filepath.Dir(core) != filepath.Clean(backups) ||
		!coreCopyName.MatchString(filepath.Base(core)) {
		return ""
	}
	return core
}

// unreadVersion is the Current of an addon of the chain whose schema
// version could not be read: its update is taken as not finished.
const unreadVersion = -1

// removedVersion is the Current of an addon of the chain that is no longer
// added (removed with its data kept, or erased): it no longer holds the
// update open (chainDone).
const removedVersion = -2

// coreCopyName matches the copies the core takes before it migrates.
var coreCopyName = regexp.MustCompile(`^orrby-\d+-to-\d+-\d{8}T\d{6}Z\.db$`)

// chainCopyName matches the copies a chain may name: Boot's and Apply's,
// and the core's (coreCopyFor).
var chainCopyName = regexp.MustCompile(
	`^orrby-before-(?:` + updateCopyWhat + `|` + backupWhat + `)-\d{8}T\d{6}Z(?:-\d+)?\.db$|` + coreCopyName.String())

// planCopy says, from the addons' schema versions (those about to migrate,
// and those of chain: chainVersions) and the update left unfinished (nil
// when none), which copy to reuse: chain's, while the update it was taken
// for has not finished (chainDone). The copy was taken before any migration
// of that update, so it stands for every addon: one that joins the update
// since (joinChain), or was first installed during it (From 0), is held at
// an older version, or not installed, which the build of before the update
// accepts. It returns "" when a new copy is needed: chain is nil, its update
// finished (a stale row), or an addon has a schema older than chain's From
// (the row does not describe this database), or when nothing awaits a copy.
func planCopy(vs []schemaVersion, chain *updateChain) string {
	ids := awaitingCopy(vs)
	if len(ids) == 0 || chain == nil || chain.Copy == "" || chainDone(*chain, vs) {
		return ""
	}
	current := make(map[string]int64, len(vs))
	for _, v := range vs {
		current[v.ID] = v.Current
	}
	for _, id := range ids {
		if from, ok := chain.From[id]; ok && from > current[id] {
			return ""
		}
	}
	return chain.Copy
}

// joinChain is chain once the addons of vs that await a copy belong to its
// update: one not in it joins at its version now (the copy holds it at that
// version or older), and the version each aims at (To) is raised to the
// build's last one. changed says whether the row must be written again.
func joinChain(chain updateChain, vs []schemaVersion) (next updateChain, changed bool) {
	next = chain
	next.From, next.To = maps.Clone(chain.From), maps.Clone(chain.To)
	if next.From == nil {
		next.From = map[string]int64{}
	}
	if next.To == nil {
		next.To = map[string]int64{}
	}
	for _, v := range vs {
		if v.Current <= 0 || v.Current >= v.Known {
			continue
		}
		if _, ok := next.From[v.ID]; !ok {
			next.From[v.ID], changed = v.Current, true
		}
		if to, ok := next.To[v.ID]; !ok || to < v.Known {
			next.To[v.ID], changed = v.Known, true
		}
	}
	return next, changed
}

// chainDone says whether the update chain was taken for has finished: each
// addon of it, among vs, reached the version the update brings it to (To;
// the build's last one when the row does not say), was erased, or is no
// longer added (removedVersion: removed with its data kept; added again, it is in
// vs at its version, and begins an update of its own if none is left). An
// addon of chain whose version could not be read (unreadVersion) has not
// finished; one that this build does not have is not in vs.
func chainDone(chain updateChain, vs []schemaVersion) bool {
	for _, v := range vs {
		if _, ok := chain.From[v.ID]; !ok || v.Current == removedVersion {
			continue
		}
		if v.Current < 0 {
			return false
		}
		target := v.Known
		if to, ok := chain.To[v.ID]; ok {
			target = to
		}
		if v.Current > 0 && v.Current < target {
			return false
		}
	}
	return true
}

// loadChain reads the update left unfinished: nil when there is none, when
// its row cannot be read as one, or when its copy is gone (removed by hand):
// a new copy is taken then. A row this start may not take up (chainFresh)
// is dropped, and nil returned; one it takes up records this start's boot
// counter. An error leaves the row as it was.
func (r *Registry) loadChain(ctx context.Context) (*updateChain, error) {
	var raw string
	err := r.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, chainKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the copy of the unfinished update: %w", err)
	}
	var c updateChain
	if err := json.Unmarshal([]byte(raw), &c); err != nil || !chainCopyName.MatchString(c.Copy) {
		r.logger.Warn("the copy of the unfinished update is not readable: a new copy is taken", "value", raw)
		return nil, nil
	}
	boot, err := db.BootCount(ctx, r.db)
	if err != nil {
		return nil, fmt.Errorf("read the boot counter: %w", err)
	}
	if !chainFresh(c, r.version, boot) {
		if err := r.dropChain(ctx); err != nil {
			return nil, err
		}
		r.logger.Warn("an update of the addons left unfinished by another version, or before another Orrby started, is closed: "+
			"its copy stays among the copies, and the update copies again",
			"backup", c.Copy, "version", c.Version, "boot", c.Boot, "now_version", r.version, "now_boot", boot)
		return nil, nil
	}
	path := filepath.Join(r.backups, c.Copy)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		r.logger.Warn("the copy taken before the unfinished update is gone: a new copy is taken", "backup", path)
		return nil, nil
	}
	if c.Boot != boot {
		c.Boot = boot
		if err := r.writeChain(ctx, c); err != nil {
			return nil, err
		}
	}
	return &c, nil
}

// chainVersions returns vs and the schema versions of chain's addons that vs
// does not hold (Boot does not start a removed addon, Apply holds only the
// addons it adds), read as readVersion does; unreadVersion for one that
// cannot be read, removedVersion for one no longer added. An addon this build does
// not have is left out. When the added addons cannot be listed, each counts
// as added: the update stays open.
func (r *Registry) chainVersions(ctx context.Context, chain updateChain, vs []schemaVersion) []schemaVersion {
	all := slices.Clone(vs)
	have := make(map[string]bool, len(vs))
	for _, v := range vs {
		have[v.ID] = true
	}
	var added map[string]bool
	if rows, err := r.q.ListAddedAddons(ctx); err != nil {
		r.logger.Warn("list the added addons for the unfinished update", "error", err.Error())
	} else {
		added = make(map[string]bool, len(rows))
		for _, row := range rows {
			added[row.ID] = true
		}
	}
	for _, id := range slices.Sorted(maps.Keys(chain.From)) {
		e := r.byID[id]
		if e == nil || have[id] {
			continue
		}
		if added != nil && !added[id] {
			all = append(all, schemaVersion{ID: id, Current: removedVersion})
			continue
		}
		v, err := r.readVersion(ctx, e)
		if err != nil {
			r.logger.Warn("read the addon's schema version for the unfinished update", "addon", id, "error", err.Error())
			v = schemaVersion{ID: id, Current: unreadVersion}
		}
		all = append(all, v)
	}
	return all
}

// reuseChain returns the copy taken before the update left unfinished, when
// that update has not finished (planCopy), once the addons of vs that await
// a copy are recorded in its row (joinChain); "" when a new copy is needed.
// The row is never replaced while its update has not finished: an error
// writing it is returned, and the caller migrates nothing.
func (r *Registry) reuseChain(ctx context.Context, vs []schemaVersion) (string, error) {
	chain, err := r.loadChain(ctx)
	if err != nil || chain == nil {
		return "", err
	}
	all := r.chainVersions(ctx, *chain, vs)
	reuse := planCopy(all, chain)
	if reuse == "" {
		return "", nil
	}
	if next, changed := joinChain(*chain, all); changed {
		if err := r.writeChain(ctx, next); err != nil {
			return "", err
		}
	}
	return filepath.Join(r.backups, reuse), nil
}

// newChain copies the database (BackupBefore, named after what) before an
// update of the addons begins, and records the copy in chainKey, with this
// version and start (chainFresh). The row an earlier update left (stale or
// closed: planCopy reuses it otherwise) is dropped first, so the copy never
// holds one. core, when set (coreCopyFor), is the core's copy of this start:
// it is recorded instead of taking a second copy. When the row cannot be
// written, a copy taken here is removed and there is none: a copy that a
// retry would not find again is never left to be pruned instead of the next.
func (r *Registry) newChain(ctx context.Context, vs []schemaVersion, what, core string) (string, error) {
	if err := r.dropChain(ctx); err != nil {
		return "", err
	}
	boot, err := db.BootCount(ctx, r.db)
	if err != nil {
		return "", fmt.Errorf("read the boot counter: %w", err)
	}
	path := core
	if path == "" {
		if path, err = db.BackupBefore(ctx, r.db, r.backups, what, r.now(), r.logger); err != nil {
			return "", err
		}
	}
	c := updateChain{Copy: filepath.Base(path), From: make(map[string]int64, len(vs)), To: make(map[string]int64, len(vs)),
		Version: r.version, Boot: boot}
	for _, v := range vs {
		c.From[v.ID], c.To[v.ID] = v.Current, v.Known
	}
	if err := r.writeChain(ctx, c); err != nil {
		if core != "" {
			return "", err
		}
		if rmErr := os.Remove(path); rmErr != nil {
			r.logger.Error("remove a copy that could not be recorded", "backup", path, "error", rmErr.Error())
		}
		return "", err
	}
	return path, nil
}

func (r *Registry) writeChain(ctx context.Context, c updateChain) error {
	raw, err := json.Marshal(c)
	if err == nil {
		_, err = r.db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, chainKey, string(raw))
	}
	if err != nil {
		return fmt.Errorf("record the copy taken before this update: %w", err)
	}
	return nil
}

func (r *Registry) dropChain(ctx context.Context) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, chainKey); err != nil {
		return fmt.Errorf("forget the copy of an earlier update: %w", err)
	}
	return nil
}

// settleChain forgets the update left unfinished once it has finished
// (chainDone). It returns the chain's copy, for the pruning to keep, and
// whether the update is still pending: true too when the chain's versions
// or its row cannot be read or dropped (the copy is kept, the next run
// settles it). r.mu is held.
func (r *Registry) settleChain(ctx context.Context) (string, bool) {
	chain, err := r.loadChain(ctx)
	if err != nil {
		r.logger.Error("read the copy of the unfinished update", "error", err.Error())
		return "", true
	}
	if chain == nil {
		return "", false
	}
	path := filepath.Join(r.backups, chain.Copy)
	if !chainDone(*chain, r.chainVersions(ctx, *chain, nil)) {
		return path, true
	}
	if err := r.dropChain(ctx); err != nil {
		r.logger.Error("the update finished", "backup", path, "error", err.Error())
		return path, true
	}
	r.logger.Info("the update of the addons finished: the copy taken before it is kept", "backup", path)
	return path, false
}

// readVersion reads an addon's schema version and the build's last one,
// without migrating and without creating its version table.
func (r *Registry) readVersion(ctx context.Context, e *entry) (schemaVersion, error) {
	var m addon.Manifest
	if err := safe(r.logger.With("addon", e.id), "manifest", func() error { m = e.addon.Manifest(); return nil }); err != nil {
		return schemaVersion{}, err
	}
	v := schemaVersion{ID: e.id}
	var known int64
	var p *goose.Provider
	if err := safe(r.logger.With("addon", e.id), "migrations", func() error {
		var err error
		p, known, err = provider(r.db, e.addon, m)
		return err
	}); err != nil {
		return schemaVersion{}, err
	}
	if p == nil {
		return v, nil
	}
	v.Known = known
	var n int
	if err := r.db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`,
		addon.VersionTable(m.ID)).Scan(&n); err != nil {
		return schemaVersion{}, err
	}
	if n == 0 {
		return v, nil
	}
	cur, err := p.GetDBVersion(ctx)
	if err != nil {
		return schemaVersion{}, fmt.Errorf("read schema version: %w", err)
	}
	v.Current = cur
	return v, nil
}

// provider returns the goose provider of an addon's migrations, once
// addon.Validate accepted them, and the build's last version; nil when it
// has none.
func provider(database *sql.DB, a addon.Addon, m addon.Manifest) (*goose.Provider, int64, error) {
	fsys := a.Migrations()
	if err := addon.Validate(m, fsys); err != nil {
		return nil, 0, err
	}
	if fsys == nil {
		return nil, 0, nil
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, database, fsys,
		goose.WithTableName(addon.VersionTable(m.ID)), goose.WithDisableGlobalRegistry(true))
	if errors.Is(err, goose.ErrNoMigrations) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("load migrations: %w", err)
	}
	sources := p.ListSources()
	return p, sources[len(sources)-1].Version, nil
}

// pruneUpdateCopies removes the older copies taken before the addons
// migrated, once the update this boot copied for has finished (settleChain):
// a failed or pending migration keeps them all. The copy taken before the
// update began is kept, as the newest.
func (r *Registry) pruneUpdateCopies(ctx context.Context, c priorCopy, starting []*entry) {
	first, pending := r.settleChain(ctx)
	if c.Path == "" || pending {
		return
	}
	for _, e := range starting {
		if run := e.cur.Load(); run != nil && run.state == api.AddonInError && run.migrationFailed {
			return
		}
	}
	if err := db.PruneBefore(r.backups, updateCopyWhat, keepUpdateCopies, c.Path, first); err != nil {
		r.logger.Error("remove the older copies taken before the addons migrated", "error", err.Error())
	}
}
