package api

import (
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// A refused SSO sign-in is written once to the journal, by ssoAccount once
// the account is known (owner's decision, 2026-12-15): an Entra ID account
// the SSO's own gate would refuse signs in, and writes no refusal.
func TestSSORefusedOnce(t *testing.T) {
	f := &fakeDirectory{}
	e, _, _ := newEntraEnv(t, f)
	refusals := func() int { return e.count(`SELECT count(*) FROM audit_log WHERE action = 'directory.sso_refused'`) }

	// The SSO's gate refuses a person outside the tenant: one line.
	rec := e.ssoWith(f, addon.Identity{Issuer: linkIssuer, Subject: "sub-out", Username: "out", Refusal: addon.SSORefusalAccessGroup})
	if loc := rec.Header().Get("Location"); loc == "/" {
		t.Fatal("a refused identity signed in")
	}
	if n, by := refusals(), e.ssoRefusals(addon.SSORefusalAccessGroup); n != 1 || by != 1 {
		t.Fatalf("gate refusal: %d lines, %d of access_group", n, by)
	}

	// Eva, linked and of the tenant, outside the SSO's gate: signed in,
	// no line.
	sessionCookieOf(t, e.ssoWith(f, e.evaIdentity(false)))
	if n := refusals(); n != 1 {
		t.Fatalf("an Entra ID sign-in wrote %d refusals", n-1)
	}

	// A person of the tenant whom no sync brought: one line, its reason.
	e.ssoWith(f, addon.Identity{Issuer: linkIssuer, Subject: "sub-new", Username: "new", Allowed: true,
		TenantID: entraTenant, ObjectID: "oid-new"})
	if n, by := refusals(), e.ssoRefusals("entra_not_synced"); n != 2 || by != 1 {
		t.Fatalf("not synced: %d lines, %d of entra_not_synced", n, by)
	}
	if e.count(`SELECT count(*) FROM users WHERE username = 'new'`) != 0 {
		t.Error("an account was created for a person of the tenant")
	}
	_ = http.StatusOK
}
