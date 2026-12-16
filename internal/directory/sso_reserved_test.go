package directory

import (
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

func TestReservedName(t *testing.T) {
	for _, n := range []string{"admin", "Administrator", " ROOT ", "orrby", "system", "support", "security",
		"postmaster", "webmaster"} {
		if !ReservedName(n) {
			t.Errorf("%q is not reserved", n)
		}
	}
	for _, n := range []string{"alex", "admins", "rooted", "", "kim"} {
		if ReservedName(n) {
			t.Errorf("%q is reserved", n)
		}
	}
}

// A reserved name is a conflict "To link", never a new account, even when
// no account holds it; an account already linked still signs in.
func TestDecideSSOReservedName(t *testing.T) {
	id := addon.Identity{Issuer: "https://id.example", Subject: "s", Username: "Root", Allowed: true}
	if got := DecideSSO(id, nil, false, EntraGate{}); got != SSOConflict {
		t.Errorf("reserved and free: %v", got)
	}
	if got := DecideSSO(id, &Account{ID: 7}, false, EntraGate{}); got != SSOSignIn {
		t.Errorf("reserved but linked: %v", got)
	}
	id.Allowed = false
	if got := DecideSSO(id, nil, false, EntraGate{}); got != SSORefuse {
		t.Errorf("reserved, outside the gate: %v", got)
	}
}

func TestSSORefusalOf(t *testing.T) {
	if got := addon.SSORefusalOf(addon.ErrDirectoryUnavailable); got != addon.SSORefusalProviderUnreachable {
		t.Errorf("unavailable: %q", got)
	}
	if got := addon.SSORefusalOf(&addon.LoginRefused{Reason: addon.SSORefusalClaimType, Err: addon.ErrNotFound}); got != addon.SSORefusalClaimType {
		t.Errorf("named: %q", got)
	}
	if got := addon.SSORefusalOf(addon.ErrNotFound); got != addon.SSORefusalTokenInvalid {
		t.Errorf("other: %q", got)
	}
}
