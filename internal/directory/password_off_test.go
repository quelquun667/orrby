package directory

import (
	"context"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// buttonSSO is an SSO addon as the core sees it that says nothing of the
// option: an issuer and an open or closed sign-in.
type buttonSSO struct {
	issuer string
	open   bool
}

func (p buttonSSO) Issuer() string { return p.issuer }
func (buttonSSO) Begin(context.Context, addon.LoginStart) (string, error) {
	return "", nil
}
func (buttonSSO) Finish(context.Context, addon.LoginFinish) (addon.Identity, error) {
	return addon.Identity{}, nil
}
func (p buttonSSO) SignInOpen() bool  { return p.open }
func (buttonSSO) ButtonLabel() string { return "" }

// policySSO also says whether the option is on (#325).
type policySSO struct {
	buttonSSO
	off bool
}

func (p policySSO) LinkedNoPassword() bool { return p.off }

func TestLinkedNoPasswordOf(t *testing.T) {
	// Entra ID ready for the issuer is a gate too (option #325 on).
	{
		closed := policySSO{buttonSSO: buttonSSO{issuer: "https://idp.example"}, off: true}
		if !LinkedNoPasswordOf(closed, true) || LinkedNoPasswordOf(closed, false) {
			t.Error("Entra ID alone does not open the option")
		}
	}
	open := buttonSSO{issuer: "https://idp.example", open: true}
	cases := []struct {
		name string
		el   addon.ExternalLogin
		want bool
	}{
		{"no SSO addon (removed or never added)", nil, false},
		{"option off", policySSO{buttonSSO: open}, false},
		{"option on", policySSO{buttonSSO: open, off: true}, true},
		{"addon stopped or not set: no issuer", policySSO{buttonSSO: buttonSSO{open: true}, off: true}, false},
		{"sign-in closed (no secret or gate)", policySSO{buttonSSO: buttonSSO{issuer: open.issuer}, off: true}, false},
		{"addon that does not say", open, false},
	}
	for _, c := range cases {
		if got := LinkedNoPasswordOf(c.el, false); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSSORequired(t *testing.T) {
	local := Account{Source: SourceLocal, HasPassword: true}
	rescue := Account{Source: SourceLocal, IsAdmin: true, HasPassword: true}
	cases := []struct {
		name       string
		on, linked bool
		a          Account
		want       bool
	}{
		{"option off, linked local account", false, true, local, false},
		{"option on, account not linked", true, false, local, false},
		{"option on, linked local account", true, true, local, true},
		{"option on, linked directory account", true, true, Account{Source: SourceLDAP}, true},
		{"option on, linked rescue administrator", true, true, rescue, false},
		{"option off, linked rescue administrator", false, true, rescue, false},
		{"option on, SSO account", true, true, Account{Source: SourceOIDC}, false},
		// Not rescue administrators: a disabled one, a directory one.
		{"option on, linked disabled admin", true, true,
			Account{Source: SourceLocal, IsAdmin: true, Disabled: true, HasPassword: true}, true},
		{"option on, linked directory admin", true, true, Account{Source: SourceLDAP, IsAdmin: true}, true},
	}
	for _, c := range cases {
		if got := SSORequired(c.on, c.linked, c.a); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
