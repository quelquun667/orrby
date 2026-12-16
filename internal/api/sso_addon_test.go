package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addons/sso"
	"github.com/quelquun667/orrby/internal/addons/sso/ssotest"
)

// realSSO hands the core the real sso addon (#305), talking to a fake
// OpenID Connect provider.
type realSSO struct{ l addon.ExternalLogin }

func (realSSO) PasswordVerifier() (addon.PasswordVerifier, bool) { return nil, false }
func (realSSO) EntraLinker() (addon.TenantLinker, bool)          { return nil, false }
func (r realSSO) ExternalLogin() (addon.ExternalLogin, bool)     { return r.l, true }

func ssoAddonFor(t *testing.T, p *ssotest.Provider, edit func(map[string]any)) *sso.Addon {
	t.Helper()
	ctx := context.Background()
	a := sso.New()
	if err := a.Start(ctx, &addontest.Host{AddonID: sso.ID}); err != nil {
		t.Fatal(err)
	}
	// Adapted: the SSO is closed by default (owner's decision, 2026-11-26),
	// so the settings of the tests accept the fake provider's domain.
	s := map[string]any{"issuer": p.Issuer, "clientId": p.ClientID, "caCert": p.CA(),
		"allowedDomains": []string{"example.org"}}
	if edit != nil {
		edit(s)
	}
	raw, _ := json.Marshal(s)
	if err := a.Apply(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if err := a.SetClientSecret(ctx, p.ClientSecret); err != nil {
		t.Fatal(err)
	}
	return a
}

// ssoRoundTrip runs /auth/sso/start, the browser at the provider, then
// /auth/sso/callback, and returns the callback's answer.
func ssoRoundTrip(t *testing.T, e *testEnv, p *ssotest.Provider, ret string) (string, *http.Cookie) {
	t.Helper()
	rec := e.do(http.MethodGet, "/api/v1/auth/sso/start?return="+url.QueryEscape(ret), nil)
	wantStatus(t, rec, http.StatusFound)
	authURL := rec.Header().Get("Location")
	if !strings.HasPrefix(authURL, p.Issuer+"/authorize?") {
		t.Fatalf("sent to %q", authURL)
	}
	var c *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		if isCookie(ck, ssoCookie) && ck.Value != "" {
			c = ck
		}
	}
	if c == nil {
		t.Fatal("no SSO cookie")
	}
	code, state := p.Authorize(t, authURL)
	rec = e.do(http.MethodGet, "/api/v1/auth/sso/callback?"+url.Values{"code": {code}, "state": {state}}.Encode(), nil, withCookie(c))
	wantStatus(t, rec, http.StatusFound)
	for _, ck := range rec.Result().Cookies() {
		if isCookie(ck, sessionCookie) && ck.Value != "" {
			return rec.Header().Get("Location"), ck
		}
	}
	return rec.Header().Get("Location"), nil
}

func TestSSOThroughTheRealAddon(t *testing.T) {
	p := ssotest.New(t)
	e := newEnv(t)
	e.setupAdmin()
	e.useBaseURL("https://orrby.example")
	e.srv.dirAddons = realSSO{ssoAddonFor(t, p, nil)}

	loc, session := ssoRoundTrip(t, e, p, "/files")
	if loc != "/files" || session == nil {
		t.Fatalf("signed in to %q, session %v", loc, session)
	}
	if e.count(`SELECT count(*) FROM users u JOIN user_identities i ON i.user_id = u.id
		WHERE u.username = 'alex' AND u.source = 'oidc' AND u.is_admin = 0 AND u.email = 'alex@example.org'
		AND i.issuer = ? AND i.subject = 'sub-alex'`, p.Issuer) != 1 {
		t.Fatal("alex was not created as an SSO account, never an administrator")
	}
	if p.Exchanges != 1 {
		t.Errorf("%d codes exchanged, want 1 (PKCE checked by the provider)", p.Exchanges)
	}
	// Signed in again: the same account, found by (issuer, subject).
	if loc, session := ssoRoundTrip(t, e, p, "/"); loc != "/" || session == nil {
		t.Fatalf("second sign-in: %q", loc)
	}
	if e.count(`SELECT count(*) FROM users WHERE source = 'oidc'`) != 1 {
		t.Error("a second account was created")
	}

	// Forged or wrong answers of the provider: refused, no session.
	for name, set := range map[string]func(p *ssotest.Provider){
		"alg none":       func(p *ssotest.Provider) { p.Signing = ssotest.SignNone },
		"HS256":          func(p *ssotest.Provider) { p.Signing = ssotest.SignHS256PublicKey },
		"other key":      func(p *ssotest.Provider) { p.Signing = ssotest.SignOtherKey },
		"other audience": func(p *ssotest.Provider) { p.Edit = func(c map[string]any) { c["aud"] = "another-client" } },
		"other nonce":    func(p *ssotest.Provider) { p.Edit = func(c map[string]any) { c["nonce"] = "n" } },
		"other issuer":   func(p *ssotest.Provider) { p.Edit = func(c map[string]any) { c["iss"] = "https://evil.example" } },
	} {
		p.Set(func(p *ssotest.Provider) { p.Signing, p.Edit = ssotest.SignRS256, nil; set(p) })
		if loc, session := ssoRoundTrip(t, e, p, "/"); loc != "/login?sso=failed" || session != nil {
			t.Errorf("%s: sent to %q, session %v", name, loc, session)
		}
	}
}

func TestSSOAccessGroupThroughTheCore(t *testing.T) {
	p := ssotest.New(t)
	e := newEnv(t)
	e.setupAdmin()
	e.useBaseURL("https://orrby.example")
	e.srv.dirAddons = realSSO{ssoAddonFor(t, p, func(s map[string]any) { s["accessGroup"] = "finance" })}
	if loc, session := ssoRoundTrip(t, e, p, "/"); loc != "/login?sso=failed" || session != nil {
		t.Errorf("outside the access group: sent to %q", loc)
	}
	if e.count(`SELECT count(*) FROM users WHERE source = 'oidc'`) != 0 {
		t.Error("an account was created for a person outside the access group")
	}
}
