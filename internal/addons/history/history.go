// Package history is the version history component (issues #201 and
// #202): the switch, the settings, the routes and the counts of the removal
// dialog. The mechanics are the core's (internal/history), reached only
// through Host.History, which judges every right itself: this package
// checks the shape of each request, names the caller and turns the core's
// errors into answers (docs/addons.md, "Version history").
//
// The component has no table of its own: its lines and old contents live in
// core tables, so erasing it goes through the manifest's Erase hook.
package history

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// ID is the component's id.
const ID = "history"

// Bounds and default of the retention, in days.
const (
	MinRetentionDays     = 1
	MaxRetentionDays     = 365
	DefaultRetentionDays = 30
)

// The message keys of the settings errors (web/messages).
const (
	keyRetentionRange = "addon_history_settings_retention_range"
	keyCapRange       = "addon_history_settings_cap_range"
	keyUnknownField   = "addon_history_settings_unknown"
)

// Settings are the component's settings, as stored by the core and sent
// by Administration > Components (HistorySettings in
// web/src/lib/api/types.ts).
type Settings struct {
	// RetentionDays is 1 to 365, 30 by default.
	RetentionDays int `json:"retentionDays"`
	// UnquotedMaxBytes is the cap of the spaces without a quota, nil for
	// the default; otherwise addon.MinUnquotedMaxBytes to
	// addon.MaxUnquotedMaxBytes.
	UnquotedMaxBytes *int64 `json:"unquotedMaxBytes"`
}

// core turns the settings into what Enable takes.
func (s Settings) core() addon.HistorySettings {
	out := addon.HistorySettings{Retention: time.Duration(s.RetentionDays) * 24 * time.Hour}
	if s.UnquotedMaxBytes != nil {
		out.UnquotedMaxBytes = *s.UnquotedMaxBytes
	}
	return out
}

// ParseSettings reads stored or sent settings: empty or {} is the default,
// a missing field keeps its default. A field out of its bounds, an unknown
// field or a value of the wrong type is a *addon.FieldError (joined when
// there are several).
func ParseSettings(raw json.RawMessage) (Settings, error) {
	s := Settings{RetentionDays: DefaultRetentionDays}
	if len(bytes.TrimSpace(raw)) == 0 {
		return s, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return s, &addon.FieldError{Field: "settings", Key: keyUnknownField}
	}
	var errs []error
	for name, v := range fields {
		switch name {
		case "retentionDays":
			var n int
			if json.Unmarshal(v, &n) != nil || n < MinRetentionDays || n > MaxRetentionDays {
				errs = append(errs, &addon.FieldError{Field: name, Key: keyRetentionRange})
				continue
			}
			s.RetentionDays = n
		case "unquotedMaxBytes":
			if string(bytes.TrimSpace(v)) == "null" {
				s.UnquotedMaxBytes = nil
				continue
			}
			var n int64
			if json.Unmarshal(v, &n) != nil || n < addon.MinUnquotedMaxBytes || n > addon.MaxUnquotedMaxBytes {
				errs = append(errs, &addon.FieldError{Field: name, Key: keyCapRange})
				continue
			}
			s.UnquotedMaxBytes = &n
		default:
			errs = append(errs, &addon.FieldError{Field: name, Key: keyUnknownField})
		}
	}
	if len(errs) > 0 {
		return Settings{}, errors.Join(errs...)
	}
	return s, nil
}

// Addon is the version history component.
type Addon struct {
	mu   sync.Mutex
	host addon.Host
	// gate bounds the dry runs, counts and restores in flight (gate.go).
	gate gate
}

// New returns the component, asleep until added.
func New() *Addon { return &Addon{} }

var (
	_ addon.Addon        = (*Addon)(nil)
	_ addon.Router       = (*Addon)(nil)
	_ addon.Configurable = (*Addon)(nil)
)

// Manifest describes the component: no table (its data is the core's), no
// task (the purge is the core's), the Removed hook that stops the
// recording, the Erase hook and its count.
func (a *Addon) Manifest() addon.Manifest {
	return addon.Manifest{
		ID:             ID,
		NameKey:        "addon_history_name",
		DescriptionKey: "addon_history_description",
		Version:        "0.1.0",
		// It keeps nothing in memory and runs no task: the triggers record
		// in the core's transactions, and the purge is the core's.
		Idle:        addon.IdleCost{MemoryBytes: 0, Tasks: 0},
		Removed:     removed,
		Erase:       erase,
		EraseImpact: eraseImpact,
	}
}

// removed stops the recording when an administrator removes the component:
// what is kept stays and keeps ageing under the core's purge. Only a
// removal stops it: a shutdown of Orrby, a failed Apply or a locked secret
// store leave every space recording (the triggers write in the core's
// transactions, whatever the component's state), so that the next start
// finds the same floor. Adding it back after a removal starts a new floor.
func removed(ctx context.Context, h addon.Host) error { return h.History().Disable(ctx) }

// erase deletes every history line, the settings and every old content kept
// only for the history (the core queues them for deletion, by chunks). It
// works with the component removed, and again after an error.
func erase(ctx context.Context, h addon.Host) error { return h.History().Erase(ctx) }

// eraseImpact counts what erase deletes: "1,234 old versions", "8.2 GB".
func eraseImpact(ctx context.Context, h addon.Host) ([]addon.Count, error) {
	c, err := h.History().CountAll(ctx)
	if err != nil {
		return nil, err
	}
	return []addon.Count{
		{Key: "addon_history_impact_versions", N: c.Versions},
		{Key: "addon_history_impact_bytes", N: c.Bytes},
	}, nil
}

// Migrations: the component has no table.
func (a *Addon) Migrations() fs.FS { return nil }

// Start keeps the Host. The recording starts in Apply, which the core calls
// right after Start with the stored settings: enabling here with the
// defaults first would let a purge in between apply a retention the
// administrator did not choose.
func (a *Addon) Start(_ context.Context, h addon.Host) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.host = h
	return nil
}

// Stop lets the Host go. It does not stop the recording: Stop runs at each
// shutdown of Orrby and when the component is put in error, and stopping
// there would move the floor to the next start, putting the whole past out
// of reach. The recording stops when the component is removed (removed).
func (a *Addon) Stop(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.host = nil
	return nil
}

func (a *Addon) h() (addon.Host, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.host == nil {
		return nil, addon.ErrStopped
	}
	return a.host, nil
}

// Validate checks settings without side effects.
func (a *Addon) Validate(_ context.Context, settings json.RawMessage) error {
	_, err := ParseSettings(settings)
	return err
}

// Test has nothing to try beyond Validate: no connection, no service.
func (a *Addon) Test(ctx context.Context, settings json.RawMessage) error {
	return a.Validate(ctx, settings)
}

// Apply hands the settings to the core: on the first call it starts the
// recording, then it only changes the settings.
func (a *Addon) Apply(ctx context.Context, settings json.RawMessage) error {
	s, err := ParseSettings(settings)
	if err != nil {
		return err
	}
	h, err := a.h()
	if err != nil {
		return err
	}
	return h.History().Enable(ctx, s.core())
}
