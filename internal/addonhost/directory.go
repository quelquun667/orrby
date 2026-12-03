package addonhost

import (
	"context"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
)

var _ api.DirectoryAddons = (*Registry)(nil)

// directoryAddon returns the first added addon allowed op
// (addon.DirectoryOpAllowed, by its id) for which pick finds the interface:
// found says whether one is added; the value is nil while it is in error or
// stopping, which the core answers as "the directory does not answer". An
// addon that implements the interface without being allowed op is never
// asked.
func directoryAddon[T any](r *Registry, op addon.DirectoryOp) (v T, found bool) {
	var zero T
	for _, e := range r.order {
		t, ok := e.addon.(T)
		if !ok || !addon.DirectoryOpAllowed(e.id, e.addon.Manifest(), op) {
			continue
		}
		run := e.cur.Load()
		if run == nil {
			continue
		}
		if run.state != api.AddonRunning {
			return zero, true
		}
		return t, true
	}
	return zero, false
}

// PasswordVerifier is the added directory addon that checks passwords
// (ldap), for the core's sign-in (#303).
func (r *Registry) PasswordVerifier() (addon.PasswordVerifier, bool) {
	return directoryAddon[addon.PasswordVerifier](r, addon.OpVerifyPassword)
}

// ExternalLogin is the added addon that signs in at a provider (sso).
func (r *Registry) ExternalLogin() (addon.ExternalLogin, bool) {
	return directoryAddon[addon.ExternalLogin](r, addon.OpExternalLogin)
}

// scopedDirectory is the directory layer as one addon sees it: each method
// answers addon.ErrNoDirectory unless the addon's id is allowed it
// (addon.DirectoryOpAllowed, read from its manifest before it started).
type scopedDirectory struct {
	inner   addon.Directory
	allowed func(addon.DirectoryOp) bool
}

func (d scopedDirectory) ApplySync(ctx context.Context, s addon.Snapshot) (addon.SyncReport, error) {
	if !d.allowed(addon.OpApplySync) {
		return addon.SyncReport{}, addon.ErrNoDirectory
	}
	return d.inner.ApplySync(ctx, s)
}

func (d scopedDirectory) ReportPasswordPolicy(ctx context.Context, p addon.PasswordPolicy) error {
	if !d.allowed(addon.OpReportPasswordPolicy) {
		return addon.ErrNoDirectory
	}
	return d.inner.ReportPasswordPolicy(ctx, p)
}

func (d scopedDirectory) ApplyRights(ctx context.Context, by addon.UserID, imp addon.RightsImport) (addon.RightsReport, error) {
	if !d.allowed(addon.OpApplyRights) {
		return addon.RightsReport{}, addon.ErrNoDirectory
	}
	return d.inner.ApplyRights(ctx, by, imp)
}

func (d scopedDirectory) RecordAdminAction(ctx context.Context, e addon.DirectoryEvent) error {
	if !d.allowed(addon.OpRecordAdminAction) {
		return addon.ErrNoDirectory
	}
	return d.inner.RecordAdminAction(ctx, e)
}

func (d scopedDirectory) ResolveSIDs(ctx context.Context, sids []string) (map[string]addon.Principal, error) {
	if !d.allowed(addon.OpResolveSIDs) {
		return nil, addon.ErrNoDirectory
	}
	return d.inner.ResolveSIDs(ctx, sids)
}
