package addonhost

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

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

// copyForUpdates takes, once, the copy the addons to start need before they
// migrate (awaitingCopy), outside the start timeout of each: a large
// database must not put an addon in error for being slow. It is called by
// Boot before any addon starts; r.mu is held. When nothing awaits, it takes
// no copy and returns the zero priorCopy. When the copy fails, Err says why
// and the addons that await it are put in error by migrate (guard); the
// others start.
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
	path, err := db.BackupBefore(ctx, r.db, r.backups, updateCopyWhat, r.now(), r.logger)
	if err != nil {
		r.logger.Error("database not copied: the addons that wait for it are not migrated",
			"addons", ids, "error", err.Error())
		return priorCopy{Err: err}
	}
	r.logger.Info("database copied before the addons migrate", "backup", path, "addons", ids)
	return priorCopy{Path: path}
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
// migrated, once every addon that awaited this one migrated: a failed
// migration keeps them all.
func (r *Registry) pruneUpdateCopies(c priorCopy, starting []*entry) {
	if c.Path == "" {
		return
	}
	for _, e := range starting {
		if run := e.cur.Load(); run != nil && run.state == api.AddonInError && run.migrationFailed {
			return
		}
	}
	if err := db.PruneBefore(r.backups, updateCopyWhat, keepUpdateCopies, c.Path); err != nil {
		r.logger.Error("remove the older copies taken before the addons migrated", "error", err.Error())
	}
}
