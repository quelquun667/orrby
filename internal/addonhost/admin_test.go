package addonhost

import (
	"errors"
	"reflect"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
)

func ptr(s string) *string { return &s }

// CheckChanges, without the registry: each refusal of the contract, in its
// order, and the plan it builds.
func TestCheckChanges(t *testing.T) {
	t.Parallel()
	known := func(id string) bool { return id == "notes" || id == "sample" }
	add := func(id string) api.AddonChange { return api.AddonChange{ID: id, Action: "add"} }
	// An erase says the state it was chosen from (#173): added here.
	remove := func(id string, data, confirm *string) api.AddonChange {
		ch := api.AddonChange{ID: id, Action: "remove", Data: data, ConfirmName: confirm}
		if data != nil && *data == "erase" {
			ch.From = ptr(api.AddonFromAdded)
		}
		return ch
	}
	eraseFrom := func(from *string) api.AddonChange {
		return api.AddonChange{ID: "notes", Action: "remove", Data: ptr("erase"), ConfirmName: ptr("notes"), From: from}
	}
	for _, tc := range []struct {
		name    string
		changes []api.AddonChange
		want    error
		plan    []Change
	}{
		{"empty", nil, api.ErrAddonInvalid, nil},
		{"twice", []api.AddonChange{add("notes"), remove("notes", nil, nil)}, api.ErrAddonInvalid, nil},
		{"unknown", []api.AddonChange{add("nope")}, api.ErrAddonNotFound, nil},
		{"unknown before a bad name", []api.AddonChange{remove("notes", ptr("erase"), ptr("x")), add("nope")}, api.ErrAddonNotFound, nil},
		{"bad action", []api.AddonChange{{ID: "notes", Action: "disable"}}, api.ErrAddonInvalid, nil},
		{"data with add", []api.AddonChange{{ID: "notes", Action: "add", Data: ptr("keep")}}, api.ErrAddonInvalid, nil},
		{"name with add", []api.AddonChange{{ID: "notes", Action: "add", ConfirmName: ptr("notes")}}, api.ErrAddonInvalid, nil},
		{"bad data", []api.AddonChange{remove("notes", ptr("wipe"), nil)}, api.ErrAddonInvalid, nil},
		{"name with keep", []api.AddonChange{remove("notes", ptr("keep"), ptr("notes"))}, api.ErrAddonInvalid, nil},
		{"name without data", []api.AddonChange{remove("notes", nil, ptr("notes"))}, api.ErrAddonInvalid, nil},
		{"erase without name", []api.AddonChange{remove("notes", ptr("erase"), nil)}, api.ErrAddonConfirmMismatch, nil},
		{"erase with another name", []api.AddonChange{remove("notes", ptr("erase"), ptr("sample"))}, api.ErrAddonConfirmMismatch, nil},
		{"erase with the name in capitals", []api.AddonChange{remove("notes", ptr("erase"), ptr("Notes"))}, api.ErrAddonConfirmMismatch, nil},
		{"erase with a space", []api.AddonChange{remove("notes", ptr("erase"), ptr("notes "))}, api.ErrAddonConfirmMismatch, nil},
		{"a bad name refuses the whole plan", []api.AddonChange{add("sample"), remove("notes", ptr("erase"), ptr(""))}, api.ErrAddonConfirmMismatch, nil},
		{"erase without from", []api.AddonChange{eraseFrom(nil)}, api.ErrAddonInvalid, nil},
		{"erase from an unknown state", []api.AddonChange{eraseFrom(ptr("absent"))}, api.ErrAddonInvalid, nil},
		{"erase from nothing", []api.AddonChange{eraseFrom(ptr(""))}, api.ErrAddonInvalid, nil},
		{"from with add, unknown", []api.AddonChange{{ID: "notes", Action: "add", From: ptr("running")}}, api.ErrAddonInvalid, nil},
		{
			"plan",
			[]api.AddonChange{add("sample"), remove("notes", ptr("erase"), ptr("notes"))},
			nil, []Change{{ID: "sample"}, {ID: "notes", Remove: true, Erase: true, From: "added"}},
		},
		{
			"from kept",
			[]api.AddonChange{{ID: "sample", Action: "add", From: ptr("removed")}, eraseFrom(ptr("removed"))},
			nil, []Change{{ID: "sample", From: "removed"}, {ID: "notes", Remove: true, Erase: true, From: "removed"}},
		},
		{"keep by default", []api.AddonChange{remove("notes", nil, nil)}, nil, []Change{{ID: "notes", Remove: true}}},
		{"keep", []api.AddonChange{remove("notes", ptr("keep"), nil)}, nil, []Change{{ID: "notes", Remove: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := CheckChanges(tc.changes, known)
			if !errors.Is(err, tc.want) || (tc.want == nil) != (err == nil) {
				t.Fatalf("CheckChanges() error = %v, want %v", err, tc.want)
			}
			if tc.want == nil && !reflect.DeepEqual(plan.Changes, tc.plan) {
				t.Fatalf("plan = %+v, want %+v", plan.Changes, tc.plan)
			}
			if tc.want != nil && len(plan.Changes) != 0 {
				t.Fatalf("a refused request gave a plan: %+v", plan.Changes)
			}
		})
	}
}

// removalImpact, without the registry: the addon's counts first, then the
// links and secrets an erase deletes, and the warnings.
func TestRemovalImpact(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		f    impactFacts
		want api.AddonImpact
	}{
		{"nothing", impactFacts{ID: "x"}, api.AddonImpact{ID: "x", Counts: []api.AddonImpactCount{}, Warnings: []string{}}},
		{
			"everything",
			impactFacts{
				ID: "notes", Counts: []addon.Count{{Key: "addon_notes_impact_notes", N: 214}, {Key: "addon_notes_impact_books", N: 0}},
				Links: 37, Secrets: 2, RequiredBy: []string{"reminders"}, Running: true, Tasks: 1,
			},
			api.AddonImpact{
				ID: "notes",
				Counts: []api.AddonImpactCount{
					{LabelKey: "addon_notes_impact_notes", Count: 214},
					{LabelKey: "addon_notes_impact_books", Count: 0},
					{LabelKey: impactLinks, Count: 37},
					{LabelKey: impactSecrets, Count: 2},
				},
				Warnings: []string{warnRequired, warnTasks},
			},
		},
		{
			"removed with its tasks, an impact that failed, a negative count",
			impactFacts{ID: "x", Counts: []addon.Count{{Key: "k", N: -3}}, Uncounted: true, Tasks: 2},
			api.AddonImpact{ID: "x", Counts: []api.AddonImpactCount{{LabelKey: "k", Count: 0}}, Warnings: []string{warnUncounted}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := removalImpact(tc.f); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("removalImpact() = %+v, want %+v", got, tc.want)
			}
		})
	}
}
