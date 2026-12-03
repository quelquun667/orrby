package api

import (
	"reflect"
	"testing"
	"time"
)

// adminAddonOf, without the registry: the state the page shows for each
// pair of addons row and live state.
func TestAdminAddonOf(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 15, 9, 30, 0, 0, time.UTC)
	base := AddonInfo{ID: "notes", NameKey: "addon_notes_name", DescriptionKey: "addon_notes_description",
		Version: "0.2.0", MemoryBytes: 2 << 20, Tasks: 1}
	with := func(f func(*AddonInfo)) AddonInfo { a := base; f(&a); return a }
	str := func(s string) *string { return &s }
	for _, tc := range []struct {
		name      string
		in        AddonInfo
		tools     bool
		state     *string
		lastError *string
	}{
		{"never added", base, false, nil, nil},
		{"never added, running somehow", with(func(a *AddonInfo) { a.Live = AddonRunning }), false, nil, nil},
		{"removed", with(func(a *AddonInfo) { a.Stored, a.AddedAt = "removed", at }), false, str("removed"), nil},
		{"added", with(func(a *AddonInfo) { a.Stored, a.AddedAt, a.Live = "added", at, AddonRunning }), false, str("added"), nil},
		{"waiting for Tools", with(func(a *AddonInfo) {
			a.Stored, a.AddedAt, a.Live, a.NeedsTools = "added", at, AddonRunning, true
		}), false, str("waiting_tools"), nil},
		{"Tools answers", with(func(a *AddonInfo) {
			a.Stored, a.AddedAt, a.Live, a.NeedsTools = "added", at, AddonRunning, true
		}), true, str("added"), nil},
		{"in error: the live reason first", with(func(a *AddonInfo) {
			a.Stored, a.AddedAt, a.Live, a.Reason, a.LastError = "added", at, AddonInError, "start: boom", "older"
		}), false, str("error"), str("start: boom")},
		{"in error, not written yet in memory", with(func(a *AddonInfo) {
			a.Stored, a.AddedAt, a.Live, a.LastError = "added", at, AddonInError, "migrations: bad"
		}), false, str("error"), str("migrations: bad")},
		{"error wins over waiting for Tools", with(func(a *AddonInfo) {
			a.Stored, a.AddedAt, a.Live, a.Reason, a.NeedsTools = "added", at, AddonInError, "x", true
		}), false, str("error"), str("x")},
		{"added but not run", with(func(a *AddonInfo) { a.Stored, a.AddedAt = "added", at }), false, str("error"), str(notStarted)},
		{"added but not run, with a reason", with(func(a *AddonInfo) {
			a.Stored, a.AddedAt, a.LastError, a.Reason = "added", at, "settings: bad", "stale"
		}), false, str("error"), str("settings: bad")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := adminAddonOf(tc.in, tc.tools)
			if !reflect.DeepEqual(got.State, tc.state) || !reflect.DeepEqual(got.LastError, tc.lastError) {
				t.Fatalf("state %v lastError %v, want %v %v", deref(got.State), deref(got.LastError), deref(tc.state), deref(tc.lastError))
			}
			if (tc.in.Stored == "") != (got.AddedAt == nil) {
				t.Fatalf("addedAt = %v for a row %q", deref(got.AddedAt), tc.in.Stored)
			}
			if got.AddedAt != nil && *got.AddedAt != "2026-11-15T09:30:00Z" {
				t.Fatalf("addedAt = %s", *got.AddedAt)
			}
			if got.ID != "notes" || got.NameKey != "addon_notes_name" || got.Version != "0.2.0" ||
				got.IdleCost != (addonIdleCostJSON{MemoryBytes: 2 << 20, Tasks: 1}) || got.NeedsTools != tc.in.NeedsTools {
				t.Fatalf("fields copied wrong: %+v", got)
			}
		})
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}
