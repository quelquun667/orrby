package audit

import (
	"errors"
	"strings"
	"testing"
)

// The lines of addon.access (#78) carry old and new without a setting: the
// two sides of a rule, a mode (true or false) or an entry ("allowed" or
// null), and nothing else under those keys.
func TestCheckAddonAccess(t *testing.T) {
	line := func(d map[string]any) Event {
		return Event{At: at, Action: AddonAccess, Target: Target{Kind: TargetAddon, ID: "notes", Label: "notes"}, Details: d}
	}
	for name, d := range map[string]map[string]any{
		"mode closed":   {"kind": "everyone", "old": true, "new": false},
		"mode opened":   {"kind": "everyone", "old": false, "new": true},
		"group added":   {"kind": "group", "group": "Compta", "old": nil, "new": "allowed"},
		"member gone":   {"kind": "user", "member": "sam", "old": "allowed", "new": nil},
		"no old at all": {"kind": "user", "member": "sam", "new": "allowed"},
	} {
		if err := Check(line(d)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, d := range map[string]map[string]any{
		"a typed value":   {"kind": "user", "member": "sam", "old": nil, "new": "editor"},
		"a number":        {"kind": "everyone", "old": 1, "new": 0},
		"a token as side": {"kind": "user", "old": "orrby_" + strings.Repeat("A", 43)},
	} {
		if err := Check(line(d)); !errors.Is(err, ErrDetailValue) && !errors.Is(err, ErrSecretDetail) {
			t.Errorf("%s: %v, want a refused value", name, err)
		}
	}
	// The exemption is for addon.access only: the same details on another
	// action still need a setting.
	other := line(map[string]any{"kind": "everyone", "old": true, "new": false})
	other.Action = AddonUpdate
	if err := Check(other); !errors.Is(err, ErrDetailKey) {
		t.Errorf("old and new without a setting on addon.update: %v, want ErrDetailKey", err)
	}
}
