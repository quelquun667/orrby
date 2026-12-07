package addonhost

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/inflight"
)

// syncSources are the addons whose addon.SyncSource the core hands to the
// caldav addon, with the one collection each serves (#68). The core finds
// them by id, never by the interfaces an addon happens to implement.
var syncSources = map[string]addon.SyncKind{"calendar": addon.SyncEvents, "reminders": addon.SyncReminders}

// calendarSync returns the sources of the running addons of syncSources, in
// the registry's order: an addon in error, stopping or removed is left out
// (its collection answers 404), and so is one whose SyncKind is not its own.
func (r *Registry) calendarSync() []addon.SyncSource {
	var out []addon.SyncSource
	for _, s := range r.calendarSources() {
		out = append(out, s.src)
	}
	return out
}

// idSource is a sync source and the id of its addon.
type idSource struct {
	id  string
	src addon.SyncSource
}

// calendarSources is calendarSync with the id of each source's addon.
func (r *Registry) calendarSources() []idSource {
	var out []idSource
	for _, e := range r.order {
		kind, listed := syncSources[e.id]
		if !listed {
			continue
		}
		src, ok := e.addon.(addon.SyncSource)
		if !ok {
			continue
		}
		if run := e.cur.Load(); run == nil || run.state != api.AddonRunning {
			continue
		}
		if src.SyncKind() != kind {
			continue
		}
		out = append(out, idSource{id: e.id, src: src})
	}
	return out
}

// otherRunning reports whether an addon of ids other than id runs.
func (r *Registry) otherRunning(ids []string, id string) bool {
	for _, o := range ids {
		if o == id {
			continue
		}
		if d := r.byID[o]; d != nil {
			if run := d.cur.Load(); run != nil && run.state == api.AddonRunning {
				return true
			}
		}
	}
	return false
}

// CalendarSync is addon.Host.CalendarSync: the sources that run now, for an
// addon granted them (addon.CalendarSyncAllowed); nil for any other, and
// once the addon is stopped.
func (h *host) CalendarSync() []addon.SyncSource {
	if !h.calsync || h.stopped.Load() {
		return nil
	}
	return h.r.calendarSync()
}

// CalendarSyncFor is addon.Host.CalendarSyncFor (#78): the sources of
// CalendarSync whose addon the account owner may use, by the core's rule
// read at each call. Given kinds, a source of another kind is left out
// before its rule is read. An error reading the rule is returned, never
// taken for "allowed".
func (h *host) CalendarSyncFor(ctx context.Context, owner addon.UserID, kinds ...addon.SyncKind) ([]addon.SyncSource, error) {
	if !h.calsync || h.stopped.Load() {
		return nil, nil
	}
	var out []addon.SyncSource
	for _, s := range h.r.calendarSources() {
		if len(kinds) > 0 && !slices.Contains(kinds, s.src.SyncKind()) {
			continue
		}
		ok, err := h.r.addonAllowed(ctx, int64(owner), s.id)
		if err != nil {
			return nil, fmt.Errorf("calendar sync of account %d: %w", owner, err)
		}
		if ok {
			out = append(out, s.src)
		}
	}
	return out, nil
}

// SyncGeneration is addon.Host.SyncGeneration, for every addon.
func (h *host) SyncGeneration(ctx context.Context) (string, error) {
	if err := h.live(); err != nil {
		return "", err
	}
	if !h.r.generatorChecked.Load() {
		prev, renewed, err := checkGenerator(ctx, h.r.db)
		if err != nil {
			return "", err
		}
		if renewed && prev != "" {
			h.r.logger.Info("calendar sync: the generated texts changed: a new sync generation, devices load their calendars again",
				"from", prev, "to", calobj.GeneratorVersion)
		}
		h.r.generatorChecked.Store(true)
	}
	return syncGeneration(ctx, h.r.db)
}

// checkGenerator draws a new sync generation when the setting
// sync.generator is not calobj.GeneratorVersion (a database written by an
// Orrby whose generated texts were others, or by one before the setting),
// and records the version: once per version. The texts changed without
// their revisions; a new generation changes every ETag and token at once.
func checkGenerator(ctx context.Context, db *sql.DB) (prev string, renewed bool, err error) {
	want := strconv.Itoa(calobj.GeneratorVersion)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", false, fmt.Errorf("sync generator: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// Asked under the write lock (BEGIN IMMEDIATE), as inflight.Gate.RunTx
	// asks: a change that ended this request committed before it is seen
	// here, and none commits until this one is over (#329, #352).
	if err := inflight.Cause(ctx); err != nil {
		return "", false, err
	}
	err = tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, api.SyncGeneratorSetting).Scan(&prev)
	switch {
	case err == nil && prev == want:
		return prev, false, nil
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return "", false, fmt.Errorf("sync generator: %w", err)
	}
	for _, kv := range [][2]string{{api.SyncGeneratorSetting, want}, {api.SyncGenerationSetting, api.NewSyncGeneration()}} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, kv[0], kv[1]); err != nil {
			return "", false, fmt.Errorf("sync generator: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return "", false, fmt.Errorf("sync generator: %w", err)
	}
	return prev, true, nil
}

// syncGeneration reads the setting sync.generation. A database that has
// none yet (made before 1.6.0) gets one at its first read; two first reads
// at once agree, the first write wins. A value that is not a generation
// (written by hand) is replaced the same way. The restore of a server
// backup writes a new one (api.renewSyncGeneration), and so do a database
// older than its storage at the start, `orrby sync renew`, and a new
// calobj.GeneratorVersion (checkGenerator).
func syncGeneration(ctx context.Context, db *sql.DB) (string, error) {
	read := func() (string, error) {
		var v string
		err := db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, api.SyncGenerationSetting).Scan(&v)
		return v, err
	}
	v, err := read()
	switch {
	case err == nil && api.ValidSyncGeneration(v):
		return v, nil
	case err == nil:
		_, err = db.ExecContext(ctx, `UPDATE settings SET value = ? WHERE key = ? AND value = ?`,
			api.NewSyncGeneration(), api.SyncGenerationSetting, v)
	case errors.Is(err, sql.ErrNoRows):
		_, err = db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO NOTHING`,
			api.SyncGenerationSetting, api.NewSyncGeneration())
	}
	if err != nil {
		return "", fmt.Errorf("sync generation: %w", err)
	}
	if v, err = read(); err != nil {
		return "", fmt.Errorf("sync generation: %w", err)
	}
	if !api.ValidSyncGeneration(v) {
		return "", fmt.Errorf("sync generation: the setting holds %d characters that are not one", len(v))
	}
	return v, nil
}
