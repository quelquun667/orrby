package addonhost

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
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
		out = append(out, src)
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

// SyncGeneration is addon.Host.SyncGeneration, for every addon.
func (h *host) SyncGeneration(ctx context.Context) (string, error) {
	if err := h.live(); err != nil {
		return "", err
	}
	return syncGeneration(ctx, h.r.db)
}

// syncGeneration reads the setting sync.generation. A database that has
// none yet (made before 1.6.0) gets one at its first read; two first reads
// at once agree, the first write wins. A value that is not a generation
// (written by hand) is replaced the same way. The restore of a server
// backup writes a new one (api.renewSyncGeneration); nothing else does.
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
