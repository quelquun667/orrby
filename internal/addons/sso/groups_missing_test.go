package sso

import (
	"context"
	"slices"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/sso/ssotest"
)

// A token without any groups claim is not the same refusal as a token whose
// groups do not list the access group.
func TestSSOAdmitSaysWhenTheGroupsClaimIsMissing(t *testing.T) {
	gated := Settings{AccessGroup: "orrby-users", GroupsClaim: "groups"}
	cases := map[string]struct {
		s       Settings
		claims  map[string]any
		allowed bool
		refusal string
	}{
		"no claim at all":    {gated, map[string]any{}, false, addon.SSORefusalGroupsMissing},
		"another claim only": {gated, map[string]any{"roles": []any{"orrby-users"}}, false, addon.SSORefusalGroupsMissing},
		"empty list":         {gated, map[string]any{"groups": []any{}}, false, addon.SSORefusalAccessGroup},
		"other groups":       {gated, map[string]any{"groups": []any{"admins"}}, false, addon.SSORefusalAccessGroup},
		"listed":             {gated, map[string]any{"groups": []any{"orrby-users"}}, true, ""},
		"claim renamed, listed": {
			Settings{AccessGroup: "orrby-users", GroupsClaim: "roles"},
			map[string]any{"roles": []any{"orrby-users"}}, true, "",
		},
		"claim renamed, only the default one": {
			Settings{AccessGroup: "orrby-users", GroupsClaim: "roles"},
			map[string]any{"groups": []any{"orrby-users"}}, false, addon.SSORefusalGroupsMissing,
		},
		"entra overage first": {
			gated,
			map[string]any{"_claim_names": map[string]any{"groups": "src1"}},
			false, addon.SSORefusalGroupsOverage,
		},
		"no gate": {Settings{GroupsClaim: "groups"}, map[string]any{}, false, addon.SSORefusalAccessGroup},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ok, why := admit(tc.s, tc.claims, addon.Identity{})
			if ok != tc.allowed || why != tc.refusal {
				t.Errorf("admit = %v %q, want %v %q", ok, why, tc.allowed, tc.refusal)
			}
		})
	}
}

// End to end: a provider that sends no groups, then the status says why.
func TestSSOSignInWithoutGroupsClaim(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, func(s map[string]any) { noGate(s); s["accessGroup"] = "orrby-users" })
	p.Set(func(p *ssotest.Provider) { p.Edit = func(c map[string]any) { delete(c, "groups") } })
	id, err := login(t, a, p, nil)
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if id.Allowed || id.Refusal != addon.SSORefusalGroupsMissing {
		t.Errorf("allowed %v, refusal %q", id.Allowed, id.Refusal)
	}
	if st := a.status(); st.LastError == nil || st.LastError.Reason != addon.SSORefusalGroupsMissing {
		t.Errorf("status: %+v", st.LastError)
	}
}

// "Test" stays OK but warns when an access group is set and the groups scope
// is not asked for.
func TestSSOTestWarnsWithoutTheGroupsScope(t *testing.T) {
	cases := map[string]struct {
		s    Settings
		want []string
	}{
		"group, default scopes":    {Settings{AccessGroup: "g", Scopes: slices.Clone(DefaultScopes)}, []string{WarningGroupsScope}},
		"group, no scopes at all":  {Settings{AccessGroup: "g"}, []string{WarningGroupsScope}},
		"group, groups asked":      {Settings{AccessGroup: "g", Scopes: []string{"openid", "email", "profile", "groups"}}, []string{}},
		"domains only":             {Settings{AllowedDomains: []string{"example.org"}}, []string{}},
		"group, groups-like scope": {Settings{AccessGroup: "g", Scopes: []string{"openid", "groups2"}}, []string{WarningGroupsScope}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := warningsOf(tc.s); !slices.Equal(got, tc.want) || got == nil {
				t.Errorf("warningsOf = %#v, want %#v", got, tc.want)
			}
		})
	}

	p := ssotest.New(t)
	a, h := started(t, p, func(s map[string]any) { noGate(s); s["accessGroup"] = "orrby-users" })
	rep := a.probe(context.Background(), h, a.settings)
	if !rep.OK || !slices.Equal(rep.Warnings, []string{WarningGroupsScope}) {
		t.Errorf("Test without the groups scope: %+v", rep)
	}
	withGroups := a.settings
	withGroups.Scopes = append(slices.Clone(withGroups.Scopes), "groups")
	rep = a.probe(context.Background(), h, withGroups)
	if !rep.OK || len(rep.Warnings) != 0 || rep.Warnings == nil {
		t.Errorf("Test with the groups scope: %+v", rep)
	}
}
