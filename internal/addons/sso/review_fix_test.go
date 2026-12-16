package sso

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addons/sso/ssotest"
	"github.com/quelquun667/orrby/internal/scheduler/schedtest"
)

// The fixes of the security review of #314.

// noGate removes the accepted domains the test settings set by default.
func noGate(s map[string]any) { delete(s, "allowedDomains") }

func TestSSOSettingsClosedByDefault(t *testing.T) {
	base := func(extra map[string]any) json.RawMessage {
		s := map[string]any{"issuer": "https://id.example", "clientId": "orrby"}
		for k, v := range extra {
			s[k] = v
		}
		raw, _ := json.Marshal(s)
		return raw
	}
	if _, err := ParseSettings(base(nil)); !hasKey(err, keyOpen) {
		t.Errorf("neither group nor domains: %v", err)
	}
	if _, err := ParseSettings(base(map[string]any{"accessGroup": "orrby-users"})); err != nil {
		t.Errorf("group only: %v", err)
	}
	s, err := ParseSettings(base(map[string]any{"allowedDomains": []string{" Example.ORG "}}))
	if err != nil || len(s.AllowedDomains) != 1 || s.AllowedDomains[0] != "example.org" {
		t.Errorf("domains only: %+v %v", s.AllowedDomains, err)
	}
	for _, bad := range []string{"", "-x.example", "a b.example", "x@example.org", strings.Repeat("a", 64) + ".example"} {
		if _, err := ParseSettings(base(map[string]any{"allowedDomains": []string{bad}})); !hasKey(err, keyDomainInvalid) {
			t.Errorf("domain %q: %v", bad, err)
		}
	}
	// Not filled yet: no provider, no rule.
	if _, err := ParseSettings(json.RawMessage(`{}`)); err != nil {
		t.Errorf("empty settings: %v", err)
	}
	// Stored settings without a gate still load (and let nobody in).
	if _, err := parseStored(base(nil)); err != nil {
		t.Errorf("stored without a gate: %v", err)
	}
}

func TestSSOGate(t *testing.T) {
	cases := map[string]struct {
		settings func(s map[string]any)
		edit     func(c map[string]any)
		allowed  bool
		refusal  string
		name     string
	}{
		"neither group nor domains (stored)": {settings: noGate, refusal: addon.SSORefusalAccessGroup},
		"group only": {
			settings: func(s map[string]any) { noGate(s); s["accessGroup"] = "orrby-users" },
			allowed:  true, name: "alex",
		},
		"group only, outside it": {
			settings: func(s map[string]any) { noGate(s); s["accessGroup"] = "admins" },
			refusal:  addon.SSORefusalAccessGroup,
		},
		"domains only":            {allowed: true, name: "alex"},
		"email not verified":      {edit: func(c map[string]any) { c["email_verified"] = false }, refusal: addon.SSORefusalDomain},
		"email of another domain": {edit: func(c map[string]any) { c["email"] = "alex@evil.example" }, refusal: addon.SSORefusalDomain},
		"domain compared sans case": {
			settings: func(s map[string]any) { s["allowedDomains"] = []string{"EXAMPLE.org"} },
			edit:     func(c map[string]any) { c["email"] = "alex@Example.ORG"; c["preferred_username"] = "alex@EXAMPLE.org" },
			allowed:  true, name: "alex",
		},
		"name of another domain": {
			edit:    func(c map[string]any) { c["preferred_username"] = "Admin@evil.example" },
			refusal: addon.SSORefusalDomain,
		},
		"Entra groups overage": {
			settings: func(s map[string]any) { s["accessGroup"] = "orrby-users" },
			edit: func(c map[string]any) {
				delete(c, "groups")
				c["_claim_names"] = map[string]string{"groups": "src1"}
				c["_claim_sources"] = map[string]any{"src1": map[string]string{"endpoint": "https://graph.example/x"}}
			},
			refusal: addon.SSORefusalGroupsOverage,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p := ssotest.New(t)
			a, _ := started(t, p, tc.settings)
			p.Set(func(p *ssotest.Provider) { p.Edit = tc.edit })
			id, err := login(t, a, p, nil)
			if err != nil {
				t.Fatalf("Finish: %v", err)
			}
			if id.Allowed != tc.allowed || id.Refusal != tc.refusal {
				t.Errorf("allowed %v (%q), want %v (%q)", id.Allowed, id.Refusal, tc.allowed, tc.refusal)
			}
			if tc.allowed && id.Username != tc.name {
				t.Errorf("name %q, want %q", id.Username, tc.name)
			}
			if !tc.allowed {
				if st := a.status(); st.LastError == nil || st.LastError.Reason != tc.refusal {
					t.Errorf("status: %+v", st.LastError)
				}
			}
		})
	}
}

func TestSSOClaimTypeNamed(t *testing.T) {
	for name, edit := range map[string]func(c map[string]any){
		"amr as a string":   func(c map[string]any) { c["amr"] = "mfa" },
		"groups as numbers": func(c map[string]any) { c["groups"] = []any{1, 2} },
	} {
		t.Run(name, func(t *testing.T) {
			p := ssotest.New(t)
			a, _ := started(t, p, func(s map[string]any) { s["accessGroup"] = "orrby-users" })
			p.Set(func(p *ssotest.Provider) { p.Edit = edit })
			_, err := login(t, a, p, nil)
			if err == nil || addon.SSORefusalOf(err) != addon.SSORefusalClaimType {
				t.Fatalf("err %v, reason %q", err, addon.SSORefusalOf(err))
			}
		})
	}
}

func TestSSOStatusAndTestSayOpen(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, noGate)
	if st := a.status(); !st.Open {
		t.Error("status: not open")
	}
	raw, _ := json.Marshal(map[string]any{"issuer": p.Issuer, "clientId": p.ClientID, "caCert": p.CA()})
	if err := a.Test(context.Background(), raw); !hasKey(err, ProblemOpen) {
		t.Errorf("Test: %v", err)
	}
}

func TestSSOAnswersBounded(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, nil)
	p.Set(func(p *ssotest.Provider) { p.Padding = 5 << 20 })
	s := a.settings
	client, err := newClient(s, a.clock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := discover(context.Background(), s, client, time.Now()); err == nil ||
		!strings.Contains(err.Error(), errTooLarge.Error()) {
		t.Errorf("discovery of 5 MiB: %v", err)
	}
	if err := fetchKeys(context.Background(), client, p.Issuer+"/jwks"); err == nil {
		t.Error("key set of 5 MiB read")
	}
	// Under the bound, it works.
	p.Set(func(p *ssotest.Provider) { p.Padding = 512 << 10 })
	if _, err := discover(context.Background(), s, client, time.Now()); err != nil {
		t.Errorf("discovery of 512 KiB: %v", err)
	}
}

func TestSSOKeyRotation(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, nil)
	if _, err := login(t, a, p, nil); err != nil {
		t.Fatal(err)
	}
	before := p.KeyFetches
	p.Rotate(t)
	// An unknown kid makes go-oidc read the key set again.
	if id, err := login(t, a, p, nil); err != nil || !id.Allowed {
		t.Fatalf("after the rotation: %v", err)
	}
	if p.KeyFetches <= before {
		t.Errorf("the key set was not read again (%d reads)", p.KeyFetches)
	}
	// A token signed by the retired key is refused.
	// Adapted (#337): go-oidc (v3.21.0, RemoteKeySet.keysFromRemote) hands
	// the new key set to the waiting login before its goroutine swaps the
	// cache, so for an instant the cache still holds the retired key, and a
	// login right then is accepted (seen once in CI, under -race). The swap
	// is waited for; a key set that keeps the retired key still fails.
	p.Set(func(p *ssotest.Provider) { p.Signing = ssotest.SignRetired })
	var err error
	schedtest.Eventually(t, "the retired key to be refused", func() bool {
		_, err = login(t, a, p, nil)
		return err != nil
	})
	if addon.SSORefusalOf(err) != addon.SSORefusalTokenInvalid {
		t.Fatalf("retired key: %v", err)
	}
}

func TestSSOExpiredCA(t *testing.T) {
	p := ssotest.New(t)
	ctx := context.Background()
	later := p.Server.Certificate().NotAfter.Add(24 * time.Hour)
	a := New()
	a.now = func() time.Time { return later }
	host := &addontest.Host{AddonID: ID}
	if err := a.Start(ctx, host); err != nil {
		t.Fatal(err)
	}
	// Stored settings with a CA that expired: Apply works.
	apply(t, a, p, nil)
	if err := a.SetClientSecret(ctx, p.ClientSecret); err != nil {
		t.Fatal(err)
	}
	if st := a.status(); !st.CAExpired {
		t.Error("status: the expired CA is not said")
	}
	_, err := a.Begin(ctx, addon.LoginStart{State: "s", Nonce: "n", Challenge: "c", RedirectURL: callbackURL})
	if !errors.Is(err, addon.ErrDirectoryUnavailable) || addon.SSORefusalOf(err) != addon.SSORefusalProviderUnreachable {
		t.Fatalf("Begin with an expired CA: %v", err)
	}
	if st := a.status(); st.LastError == nil || st.LastError.Reason != addon.SSORefusalProviderUnreachable {
		t.Errorf("status: %+v", st.LastError)
	}
	// "Test" says it is the certificate.
	if rep := a.probe(ctx, host, a.settings); len(rep.Problems) == 0 || rep.Problems[0] != ProblemCertificate {
		t.Errorf("Test: %+v", rep.Problems)
	}
}

// The checks of the review, kept.

func TestSSOES256Accepted(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, nil)
	p.Set(func(p *ssotest.Provider) { p.Signing = ssotest.SignES256 })
	if _, err := login(t, a, p, nil); err != nil {
		t.Fatalf("ES256: %v", err)
	}
}

func TestSSODates(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(c map[string]any)
		ok   bool
	}{
		"without exp":                   {edit: func(c map[string]any) { delete(c, "exp") }},
		"nbf in the future":             {edit: func(c map[string]any) { c["nbf"] = time.Now().Add(time.Hour).Unix() }},
		"iat a year ago, exp in future": {edit: func(c map[string]any) { c["iat"] = time.Now().AddDate(-1, 0, 0).Unix() }, ok: true},
	} {
		t.Run(name, func(t *testing.T) {
			p := ssotest.New(t)
			a, _ := started(t, p, nil)
			p.Set(func(p *ssotest.Provider) { p.Edit = tc.edit })
			if _, err := login(t, a, p, nil); (err == nil) != tc.ok {
				t.Errorf("err %v, want ok %v", err, tc.ok)
			}
		})
	}
}

func TestSSOSecretNeverInError(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, nil)
	stored := p.ClientSecret
	p.Set(func(p *ssotest.Provider) { p.ClientSecret = "another" })
	if _, err := login(t, a, p, nil); err == nil || strings.Contains(err.Error(), stored) {
		t.Fatalf("error: %v", err)
	}
}

// "Test" against another issuer never sends the secret there, and the
// saved issuer's secret stays.
func TestSSOTestOtherIssuer(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, nil)
	p2 := ssotest.New(t)
	raw, _ := json.Marshal(map[string]any{"issuer": p2.Issuer, "clientId": p2.ClientID, "caCert": p2.CA(),
		"allowedDomains": []string{"example.org"}})
	if err := a.Test(context.Background(), raw); !hasKey(err, ProblemNoSecret) {
		t.Errorf("Test against another issuer: %v", err)
	}
	if p2.Exchanges != 0 {
		t.Error("an exchange with the other issuer")
	}
	if a.Issuer() == "" {
		t.Error("the saved issuer's secret is gone")
	}
}

// ValidateGated: without a directory gate, settings with neither an access
// group nor domains are refused (addon_sso_settings_open); with Entra ID
// added, taken; the other rules hold either way (owner's decision,
// 2026-12-15).
func TestSSOValidateGated(t *testing.T) {
	a := New()
	open := json.RawMessage(`{"issuer":"https://id.example","clientId":"orrby"}`)
	if err := a.ValidateGated(t.Context(), open, false); !hasKey(err, keyOpen) {
		t.Errorf("no directory: %v", err)
	}
	if err := a.Validate(t.Context(), open); !hasKey(err, keyOpen) {
		t.Errorf("Validate: %v", err)
	}
	if err := a.ValidateGated(t.Context(), open, true); err != nil {
		t.Errorf("with Entra ID: %v", err)
	}
	bad := json.RawMessage(`{"issuer":"http://id.example","clientId":"orrby"}`)
	if err := a.ValidateGated(t.Context(), bad, true); !hasKey(err, keyIssuerHTTPS) {
		t.Errorf("http issuer with Entra ID: %v", err)
	}
}

// claimedName: the name claim as given, else the email claim, bounded and
// without a control character; never the sub, oid nor tid.
func TestClaimedName(t *testing.T) {
	upn := "eli_example.net#EXT#@contoso.example"
	for _, tc := range []struct {
		claims map[string]any
		want   string
	}{
		{map[string]any{"preferred_username": upn, "email": "eli@example.net"}, upn},
		{map[string]any{"email": "eli@example.net", "sub": "s", "oid": "o", "tid": "t"}, "eli@example.net"},
		{map[string]any{"preferred_username": "eli\x01", "email": "eli@example.net"}, "eli@example.net"},
		{map[string]any{"preferred_username": strings.Repeat("e", 129)}, ""},
		{map[string]any{"preferred_username": strings.Repeat("e", 128)}, strings.Repeat("e", 128)},
		{map[string]any{"preferred_username": 7, "sub": "s", "oid": "o"}, ""},
	} {
		if got := claimedName(tc.claims, "preferred_username"); got != tc.want {
			t.Errorf("claimedName(%v) = %q, want %q", tc.claims, got, tc.want)
		}
	}
}
