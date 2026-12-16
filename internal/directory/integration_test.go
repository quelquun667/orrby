package directory

import (
	"context"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// signIn is an ExternalLogin for PublicSSOOf: an issuer, and a button
// when withButton.
type signIn struct {
	issuer string
	open   bool
	label  string
}

func (s signIn) Issuer() string { return s.issuer }
func (signIn) Begin(context.Context, addon.LoginStart) (string, error) {
	return "", addon.ErrDirectoryUnavailable
}
func (signIn) Finish(context.Context, addon.LoginFinish) (addon.Identity, error) {
	return addon.Identity{}, addon.ErrDirectoryUnavailable
}

type signInWithButton struct{ signIn }

func (s signInWithButton) SignInOpen() bool    { return s.open }
func (s signInWithButton) ButtonLabel() string { return s.label }

func TestPublicSSOOfTellsTheButtonOnlyWhenASignInCanSucceed(t *testing.T) {
	const label = "Sign in with Entra ID"
	cases := []struct {
		name string
		el   addon.ExternalLogin
		want PublicSSO
	}{
		{"no addon", nil, PublicSSO{}},
		{"no issuer or no secret", signInWithButton{signIn{open: true, label: label}}, PublicSSO{}},
		{"closed: no access group nor domains", signInWithButton{signIn{issuer: "https://idp.example", label: label}}, PublicSSO{}},
		{"no button interface", signIn{issuer: "https://idp.example", open: true, label: label}, PublicSSO{}},
		{"open", signInWithButton{signIn{issuer: "https://idp.example", open: true, label: label}}, PublicSSO{Enabled: true, Label: label}},
		{"open, default text", signInWithButton{signIn{issuer: "https://idp.example", open: true}}, PublicSSO{Enabled: true}},
	}
	for _, c := range cases {
		if got := PublicSSOOf(c.el, false); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestPlanSyncNeverCreatesAReservedName(t *testing.T) {
	accounts := []Account{ldapAccount(1, "g-lou", "lou")}
	snap := addon.Snapshot{Users: []addon.DirectoryUser{
		dirUser("g-admin", "admin"),
		dirUser("g-root", "Root"),
		dirUser("g-lou", "orrby"), // renamed in the directory to a reserved name
		dirUser("g-sam", "sam"),
	}}
	p := PlanSync(KindLDAP, snap, accounts, nil, nil)
	if len(p.Create) != 1 || p.Create[0].Username != "sam" {
		t.Fatalf("created %+v, want sam only", p.Create)
	}
	want := map[string]string{"g-admin": "admin", "g-root": "root", "g-lou": "orrby"}
	if len(p.Conflicts) != len(want) {
		t.Fatalf("conflicts %+v, want %v", p.Conflicts, want)
	}
	for _, c := range p.Conflicts {
		if c.Kind != "user" || !SameName(c.WantedName, want[c.ExternalID]) || c.LocalID != 0 {
			t.Errorf("conflict %+v: want a user conflict for %q without a local account", c, want[c.ExternalID])
		}
	}
	if len(p.Update) != 1 || p.Update[0].Username != "lou" {
		t.Errorf("updates %+v: lou keeps its name", p.Update)
	}
	// An ignored one stays ignored.
	p = PlanSync(KindLDAP, addon.Snapshot{Users: []addon.DirectoryUser{dirUser("g-admin", "admin")}}, nil, nil, map[string]bool{"g-admin": true})
	if len(p.Conflicts) != 0 || len(p.Create) != 0 {
		t.Errorf("ignored: %+v", p)
	}
}

func TestOnTheFlyNeverCreatesAReservedName(t *testing.T) {
	res := func(name string) addon.VerifyResult {
		return addon.VerifyResult{Status: addon.VerifyOK, Member: true, Active: true,
			User: &addon.DirectoryUser{ExternalID: "g-" + name, Username: name}}
	}
	if !OnTheFly(res("sam"), false) {
		t.Error("sam is not created on the fly")
	}
	for _, name := range []string{"admin", "Root", "orrby"} {
		if OnTheFly(res(name), false) {
			t.Errorf("%s is created on the fly", name)
		}
	}
}
