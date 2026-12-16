package directory

import (
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

func TestDecideConfirm(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	p := Pending{Confirm: true, LinkUser: 7, LinkSession: "s", LinkStamp: "st", LinkStart: start}
	ok := func() LinkReturn {
		a := Account{ID: 7}
		return LinkReturn{Session: "s", SessionUser: 7, Account: &a, Stamp: "st", Holder: 7,
			Identity: addon.Identity{Subject: "sub", Allowed: true, AuthTime: start}}
	}
	if got, why := DecideConfirm(p, ok(), EntraGate{}); !got || why != "" {
		t.Fatalf("the way through: %v %q", got, why)
	}
	cases := []struct {
		name string
		p    func(*Pending)
		r    func(*LinkReturn)
		want string
	}{
		{"a link, not a confirmation", func(p *Pending) { p.Confirm = false }, nil, LinkRefusedSession},
		{"no session back", nil, func(r *LinkReturn) { r.Session = "" }, LinkRefusedSession},
		{"another session", nil, func(r *LinkReturn) { r.Session = "t" }, LinkRefusedSession},
		{"another account's session", nil, func(r *LinkReturn) { r.SessionUser = 8 }, LinkRefusedSession},
		{"account gone", nil, func(r *LinkReturn) { r.Account = nil }, LinkRefusedDisabled},
		{"account disabled", nil, func(r *LinkReturn) { r.Account.Disabled = true }, LinkRefusedDisabled},
		{"password changed", nil, func(r *LinkReturn) { r.Stamp = "other" }, LinkRefusedPassword},
		{"access rule", nil, func(r *LinkReturn) { r.Identity.Allowed = false }, LinkRefusedAccess},
		{"an old sign-in", nil, func(r *LinkReturn) { r.Identity.AuthTime = start.Add(-LinkAuthSkew - time.Second) }, LinkRefusedStaleLogin},
		{"another account's identity", nil, func(r *LinkReturn) { r.Holder = 8 }, ConfirmRefusedIdentity},
		{"an identity linked to nobody", nil, func(r *LinkReturn) { r.Holder = 0 }, ConfirmRefusedIdentity},
	}
	for _, c := range cases {
		pp, r := p, ok()
		if c.p != nil {
			c.p(&pp)
		}
		if c.r != nil {
			c.r(&r)
		}
		if got, why := DecideConfirm(pp, r, EntraGate{}); got || why != c.want {
			t.Errorf("%s: %v %q, want refused %q", c.name, got, why, c.want)
		}
	}
	// No auth_time: some providers send none; not refused (noted by the caller).
	r := ok()
	r.Identity.AuthTime = time.Time{}
	if got, _ := DecideConfirm(p, r, EntraGate{}); !got {
		t.Error("a token without auth_time is refused")
	}
}

// An Entra ID account's access rule at a confirmation (owner's decision,
// 2026-12-15): while Entra ID is ready, the sync is the gate (issuer, tid,
// oid), whatever the SSO's own rule says; removed or not ready, both hold.
func TestDecideConfirmEntra(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	const tenant, issuer = "tid-1", "https://login.example/tid-1/v2.0"
	open := EntraGate{Open: true, Tenant: tenant, Issuer: issuer}
	p := Pending{Confirm: true, LinkUser: 7, LinkSession: "s", LinkStamp: "st", LinkStart: start}
	ret := func(allowed bool, oid string) LinkReturn {
		a := Account{ID: 7, Source: SourceLDAP, Kind: KindEntra, ExternalID: "oid-eva"}
		return LinkReturn{Session: "s", SessionUser: 7, Account: &a, Stamp: "st", Holder: 7,
			Identity: addon.Identity{Issuer: issuer, Subject: "sub", Allowed: allowed, AuthTime: start,
				TenantID: tenant, ObjectID: oid}}
	}
	for _, c := range []struct {
		name string
		r    LinkReturn
		gate EntraGate
		want string
	}{
		{"ready, the SSO's gate admits no one", ret(false, "oid-eva"), open, ""},
		{"ready, the SSO's gate admits", ret(true, "oid-eva"), open, ""},
		{"ready, another oid", ret(true, "oid-other"), open, LinkRefusedAccess},
		{"ready, another tenant", func() LinkReturn { r := ret(false, "oid-eva"); r.Identity.TenantID = "tid-2"; return r }(), open, LinkRefusedAccess},
		{"ready, another issuer", func() LinkReturn { r := ret(false, "oid-eva"); r.Identity.Issuer = "https://other"; return r }(), open, LinkRefusedAccess},
		{"ready, gone from the groups", func() LinkReturn { r := ret(false, "oid-eva"); r.Account.MissingSince = 1; return r }(), open, LinkRefusedAccess},
		{"not ready, the SSO's gate refuses", ret(false, "oid-eva"), EntraGate{}, LinkRefusedAccess},
		{"not ready, the SSO's gate admits", ret(true, "oid-eva"), EntraGate{}, ""},
		{"not ready, another oid", ret(true, "oid-other"), EntraGate{}, LinkRefusedAccess},
	} {
		got, why := DecideConfirm(p, c.r, c.gate)
		if got != (c.want == "") || why != c.want {
			t.Errorf("%s: %v %q, want %q", c.name, got, why, c.want)
		}
	}
	// An LDAP account keeps the SSO's rule, Entra ID ready or not.
	r := ret(false, "oid-eva")
	r.Account.Kind = KindLDAP
	if got, why := DecideConfirm(p, r, open); got || why != LinkRefusedAccess {
		t.Errorf("an LDAP account outside the SSO's gate: %v %q", got, why)
	}
}
