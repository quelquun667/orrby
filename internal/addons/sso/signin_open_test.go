package sso

import (
	"context"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addons/sso/ssotest"
)

// SignInOpen decides whether the sign-in page shows the button: only a
// provider, its client secret and a gate (an access group or accepted
// domains) together open it.
func TestSignInOpenNeedsProviderSecretAndGate(t *testing.T) {
	p := ssotest.New(t)
	fresh := func() *Addon {
		t.Helper()
		h := &addontest.Host{AddonID: ID, CallerID: 1, Accounts: map[addon.UserID]addon.Account{1: {ID: 1, Username: "admin", IsAdmin: true}}}
		a := New()
		if err := a.Start(context.Background(), h); err != nil {
			t.Fatal(err)
		}
		return a
	}
	noGate := func(s map[string]any) { delete(s, "allowedDomains") }

	a := fresh()
	if a.SignInOpen() {
		t.Error("nothing set: open")
	}
	a = fresh()
	apply(t, a, p, nil)
	if a.SignInOpen() {
		t.Error("a provider and a gate but no client secret: open")
	}
	a = fresh()
	apply(t, a, p, noGate)
	if err := a.SetClientSecret(context.Background(), p.ClientSecret); err != nil {
		t.Fatal(err)
	}
	if a.SignInOpen() {
		t.Error("a provider and its secret but no access group nor domain: open")
	}
	a, _ = started(t, p, nil)
	if !a.SignInOpen() {
		t.Error("provider, secret and gate: closed")
	}
}
