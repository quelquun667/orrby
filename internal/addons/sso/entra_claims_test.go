package sso

import (
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addons/sso/ssotest"
)

// The tid and oid claims an Entra ID token carries (owner's decision,
// 2026-12-15): read as they are when they are short printable strings,
// "" otherwise, and never a refusal: a provider that is not Entra ID has
// neither.
func TestIdentityTenantObject(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, nil)
	const tid, oid = "abcdef01-2222-3333-4444-555555555555", "0f1e2d3c-aaaa-bbbb-cccc-000000000001"

	for _, c := range []struct {
		name             string
		set              func(p *ssotest.Provider)
		wantTID, wantOID string
	}{
		{"absent", func(*ssotest.Provider) {}, "", ""},
		{"strings", func(p *ssotest.Provider) { p.TID, p.OID = tid, oid }, tid, oid},
		{"upper case kept as sent", func(p *ssotest.Provider) { p.TID, p.OID = strings.ToUpper(tid), strings.ToUpper(oid) },
			strings.ToUpper(tid), strings.ToUpper(oid)},
		{"numbers", func(p *ssotest.Provider) { p.RawTID, p.RawOID = 12345, 67890 }, "", ""},
		{"lists", func(p *ssotest.Provider) { p.RawTID, p.RawOID = []string{tid}, []string{oid} }, "", ""},
		{"objects", func(p *ssotest.Provider) { p.RawTID, p.RawOID = map[string]string{"id": tid}, true }, "", ""},
		{"empty", func(p *ssotest.Provider) { p.RawTID, p.RawOID = "", "" }, "", ""},
		{"64 bytes", func(p *ssotest.Provider) { p.TID, p.OID = strings.Repeat("t", 64), strings.Repeat("o", 64) },
			strings.Repeat("t", 64), strings.Repeat("o", 64)},
		{"65 bytes", func(p *ssotest.Provider) { p.TID, p.OID = strings.Repeat("t", 65), strings.Repeat("o", 65) }, "", ""},
		{"control characters", func(p *ssotest.Provider) { p.TID, p.OID = tid+"\n", "\x7f"+oid }, "", ""},
	} {
		p.Set(func(p *ssotest.Provider) {
			p.TID, p.OID, p.RawTID, p.RawOID = "", "", nil, nil
			c.set(p)
		})
		id, err := login(t, a, p, nil)
		if err != nil {
			t.Errorf("%s: refused: %v", c.name, err)
			continue
		}
		if id.TenantID != c.wantTID || id.ObjectID != c.wantOID {
			t.Errorf("%s: tid %q, oid %q; want %q, %q", c.name, id.TenantID, id.ObjectID, c.wantTID, c.wantOID)
		}
		if id.Subject != "sub-alex" || !id.Allowed {
			t.Errorf("%s: the claims changed the identity: %+v", c.name, id)
		}
	}
}

func TestHasScope(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, nil)
	if !a.HasScope("profile") || !a.HasScope("openid") || a.HasScope("offline_access") {
		t.Error("the default scopes are openid, profile and email")
	}
	apply(t, a, p, func(s map[string]any) { s["scopes"] = []string{"openid", "email"} })
	if a.HasScope("profile") {
		t.Error("profile reported though the settings no longer ask for it")
	}
	if err := a.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if a.HasScope("openid") {
		t.Error("a stopped addon reports a scope")
	}
}
