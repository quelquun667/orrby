package addonhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
)

var _ api.AddonSettingsAdmin = (*Registry)(nil)

// configurable returns the addon's Configurable, or the error of the
// settings routes.
func (r *Registry) configurable(ctx context.Context, id string) (*entry, addon.Configurable, error) {
	e := r.byID[id]
	if e == nil {
		return nil, nil, fmt.Errorf("%w: %q", api.ErrAddonNotFound, id)
	}
	c, ok := e.addon.(addon.Configurable)
	if !ok {
		return nil, nil, fmt.Errorf("%w: %s", api.ErrAddonNotConfigurable, id)
	}
	state, _, err := storedRow(ctx, r.db, id)
	if err != nil {
		return nil, nil, fmt.Errorf("addons: settings of %s: %w", id, err)
	}
	if state == "" {
		return nil, nil, fmt.Errorf("%w: %s", api.ErrAddonNotAdded, id)
	}
	return e, c, nil
}

// AddonSettings is api.AddonSettingsAdmin.AddonSettings: the settings kept
// in the addon's row (added, or removed with its data kept).
func (r *Registry) AddonSettings(ctx context.Context, id string) (json.RawMessage, error) {
	if _, _, err := r.configurable(ctx, id); err != nil {
		return nil, err
	}
	var s string
	if err := r.db.QueryRowContext(ctx, `SELECT settings FROM addons WHERE id = ?`, id).Scan(&s); err != nil {
		return nil, fmt.Errorf("addons: settings of %s: %w", id, err)
	}
	return json.RawMessage(s), nil
}

var _ api.AddonSettingsNormalizer = (*Registry)(nil)

// NormalizeAddonSettings is api.AddonSettingsNormalizer: the addon's own
// reading of settings (addon.SettingsNormalizer), or settings unchanged when
// the addon has none.
func (r *Registry) NormalizeAddonSettings(id string, settings json.RawMessage) json.RawMessage {
	if e := r.byID[id]; e != nil {
		if n, ok := e.addon.(addon.SettingsNormalizer); ok {
			return n.NormalizeSettings(settings)
		}
	}
	return settings
}

// SaveAddonSettings is api.AddonSettingsAdmin.SaveAddonSettings. It runs
// under r.mu, so that no add, removal or erase crosses it: Validate, then
// Apply on the running addon (within the start timeout), then the row. A
// refused or failed Apply keeps nothing; a removed addon gets its settings
// at its next add.
func (r *Registry) SaveAddonSettings(ctx context.Context, actor, id string, settings json.RawMessage) (json.RawMessage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, c, err := r.configurable(ctx, id)
	if err != nil {
		return nil, err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, settings); err != nil {
		return nil, &api.AddonSettingsInvalid{Fields: []api.AddonFieldError{{Field: "settings", Key: "addons_settings_invalid"}}}
	}
	raw := json.RawMessage(compact.Bytes())
	log := r.logger.With("addon", id)
	validate := func() error { return c.Validate(ctx, raw) }
	if g, ok := e.addon.(addon.GateValidator); ok {
		gated, err := r.directoryGate(ctx)
		if err != nil {
			return nil, err
		}
		validate = func() error { return g.ValidateGated(ctx, raw, gated) }
	}
	if err := safe(log, "validate", validate); err != nil {
		return nil, invalidSettings(err)
	}
	if run := e.cur.Load(); run != nil && run.state == api.AddonRunning {
		if _, err := within(ctx, r.start, log, "settings", func(ctx context.Context) error { return c.Apply(ctx, raw) }); err != nil {
			return nil, fmt.Errorf("addons: apply the settings of %s: %w", id, err)
		}
	}
	if _, err := r.db.ExecContext(ctx, `UPDATE addons SET settings = ? WHERE id = ?`, string(raw), id); err != nil {
		return nil, fmt.Errorf("addons: store the settings of %s: %w", id, err)
	}
	log.Info("addon settings saved", "actor", actor)
	return raw, nil
}

// directoryGate tells whether an added addon syncs the people of a tenant
// (addon.TenantLinker, Entra ID), for addon.GateValidator: the SSO may then
// be saved without an access group nor domains. Added is enough, running or
// not: the SSO still lets nobody in by itself (owner's decision,
// 2026-12-15). r.mu is held, so no add nor removal crosses it.
func (r *Registry) directoryGate(ctx context.Context) (bool, error) {
	rows, err := r.q.ListAddedAddons(ctx)
	if err != nil {
		return false, fmt.Errorf("addons: list the added addons: %w", err)
	}
	for _, row := range rows {
		if e := r.byID[row.ID]; e != nil {
			if _, ok := e.addon.(addon.TenantLinker); ok {
				return true, nil
			}
		}
	}
	return false, nil
}

// invalidSettings turns the error of Validate into the fields of a 422:
// each *addon.FieldError (joined or not) names its field; any other error
// is a refusal of the whole settings.
func invalidSettings(err error) *api.AddonSettingsInvalid {
	out := &api.AddonSettingsInvalid{}
	errs := []error{err}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		errs = j.Unwrap()
	}
	for _, e := range errs {
		var fe *addon.FieldError
		if errors.As(e, &fe) {
			out.Fields = append(out.Fields, api.AddonFieldError{Field: fe.Field, Key: fe.Key})
		}
	}
	if len(out.Fields) == 0 {
		out.Fields = []api.AddonFieldError{{Field: "settings", Key: "addons_settings_invalid"}}
	}
	return out
}
