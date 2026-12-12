package audit

import (
	"errors"
	"testing"
)

// The lines of share.update (1.9.0) carry old and new without a setting:
// a level of a share ("read", "edit") or null, and nothing else.
func TestCheckShareUpdate(t *testing.T) {
	line := func(d map[string]any) Event {
		return Event{At: at, Action: ShareUpdate, Target: Target{Kind: TargetAddon, ID: "calendar", Label: "calendar"}, Details: d}
	}
	for name, d := range map[string]map[string]any{
		"group added":  {"target": "123", "kind": "group", "group": "Compta", "old": nil, "new": "read"},
		"read to edit": {"target": "123", "kind": "group", "group": "Compta", "old": "read", "new": "edit"},
		"member gone":  {"target": "123", "kind": "user", "member": "sam", "old": "edit", "new": nil},
		"no old":       {"target": "123", "kind": "user", "member": "sam", "new": "read"},
	} {
		if err := Check(line(d)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, d := range map[string]map[string]any{
		"a typed value": {"target": "123", "kind": "user", "member": "sam", "old": nil, "new": "owner"},
		"allowed":       {"target": "123", "kind": "user", "member": "sam", "old": "allowed", "new": nil},
		"a number":      {"target": "123", "kind": "user", "member": "sam", "old": 1, "new": 2},
		"a boolean":     {"target": "123", "kind": "user", "member": "sam", "old": false, "new": true},
	} {
		if err := Check(line(d)); !errors.Is(err, ErrDetailValue) {
			t.Errorf("%s: %v, want a refused value", name, err)
		}
	}
	// share.forget has no sides; old and new on it still need a setting.
	forget := Event{At: at, Action: ShareForget, Target: Target{Kind: TargetAddon, ID: "reminders", Label: "reminders"},
		Details: map[string]any{"target": "9", "count": 3}}
	if err := Check(forget); err != nil {
		t.Errorf("share.forget: %v", err)
	}
	forget.Details["old"] = "read"
	if err := Check(forget); !errors.Is(err, ErrDetailKey) {
		t.Errorf("share.forget with old: %v, want ErrDetailKey", err)
	}
	if ShareUpdate.Area() != "share" || ShareForget.Area() != "share" {
		t.Errorf("areas %q %q, want share", ShareUpdate.Area(), ShareForget.Area())
	}
}
