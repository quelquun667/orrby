package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAddonChangesErase(t *testing.T) {
	text := func(s string) *string { return &s }
	cases := []struct {
		name    string
		changes []AddonChange
		want    bool
	}{
		{"nothing", nil, false},
		{"an add", []AddonChange{{ID: "notes", Action: "add"}}, false},
		{"a removal without data", []AddonChange{{ID: "notes", Action: "remove"}}, false},
		{"a removal that keeps", []AddonChange{{ID: "notes", Action: "remove", Data: text("keep")}}, false},
		{"an erase from added", []AddonChange{{ID: "notes", Action: "remove", Data: text("erase"),
			ConfirmName: text("notes"), From: text(AddonFromAdded)}}, true},
		{"an erase from removed", []AddonChange{{ID: "notes", Action: "remove", Data: text("erase"),
			ConfirmName: text("notes"), From: text(AddonFromRemoved)}}, true},
		{"an add and an erase", []AddonChange{{ID: "calendar", Action: "add"},
			{ID: "notes", Action: "remove", Data: text("erase"), ConfirmName: text("notes"), From: text(AddonFromAdded)}}, true},
		{"a removal that keeps and an erase", []AddonChange{{ID: "calendar", Action: "remove", Data: text("keep")},
			{ID: "notes", Action: "remove", Data: text("erase"), From: text(AddonFromRemoved)}}, true},
		// Refused by the registry (data only goes with remove), but never
		// let through it unconfirmed.
		{"an erase on an add", []AddonChange{{ID: "notes", Action: "add", Data: text("erase")}}, true},
	}
	for _, c := range cases {
		if got := addonChangesErase(c.changes); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// countingAddons is an AddonAdmin that counts its ApplyChanges.
type countingAddons struct {
	toolsAddons
	applied *int
}

func (c countingAddons) ApplyChanges(context.Context, string, []AddonChange) ([]AddonInfo, error) {
	*c.applied++
	return nil, nil
}

// POST /admin/addons/apply asks a recent confirmation for an erase only
// (owner's decision, 2026-12-03): refused whole with 403 confirm_required
// and how to confirm, before the registry is called; a removal that keeps
// the data and an add go on; once confirmed, the erase goes through.
func TestApplyAddonsEraseAsksAConfirmation(t *testing.T) {
	applied := 0
	e := newEnv(t, func(o *Options) { o.Addons = countingAddons{applied: &applied} })
	admin := e.setupAdmin()
	apply := func(body string) *httptest.ResponseRecorder {
		return e.do(http.MethodPost, "/api/v1/admin/addons/apply", body, withCookie(admin))
	}
	erase := `{"changes":[{"id":"videopreviews","action":"remove","data":"erase","confirmName":"videopreviews","from":"added"}]}`
	keep := `{"changes":[{"id":"videopreviews","action":"remove","data":"keep"}]}`
	add := `{"changes":[{"id":"videopreviews","action":"add"}]}`
	mixed := `{"changes":[{"id":"notes","action":"add"},{"id":"videopreviews","action":"remove","data":"erase","confirmName":"videopreviews","from":"removed"}]}`

	// The setup's sign-in confirms the session.
	wantStatus(t, apply(erase), http.StatusOK)
	e.staleBy()
	for _, body := range []string{erase, mixed} {
		wantConfirmRequired(t, apply(body), confirmByPassword, false)
	}
	if applied != 1 {
		t.Fatalf("the registry was called %d times, want 1: a refused erase reached it", applied)
	}
	wantStatus(t, apply(keep), http.StatusOK)
	wantStatus(t, apply(add), http.StatusOK)
	wantStatus(t, e.do(http.MethodPost, "/api/v1/auth/confirm", map[string]any{"password": adminPassword}, withCookie(admin)),
		http.StatusNoContent)
	wantStatus(t, apply(mixed), http.StatusOK)
	if applied != 4 {
		t.Fatalf("the registry was called %d times, want 4", applied)
	}
}
