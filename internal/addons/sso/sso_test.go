package sso

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addons/sso/ssotest"
)

const callbackURL = "https://orrby.example/api/v1/auth/sso/callback"

// started is an sso addon started on a fake host, with settings pointing
// at p (edit changes them) and p's client secret stored.
func started(t *testing.T, p *ssotest.Provider, edit func(map[string]any)) (*Addon, *addontest.Host) {
	t.Helper()
	ctx := context.Background()
	h := &addontest.Host{AddonID: ID, CallerID: 1,
		Accounts: map[addon.UserID]addon.Account{1: {ID: 1, Username: "admin", IsAdmin: true}, 2: {ID: 2, Username: "kim"}}}
	a := New()
	if err := a.Start(ctx, h); err != nil {
		t.Fatal(err)
	}
	apply(t, a, p, edit)
	if err := a.SetClientSecret(ctx, p.ClientSecret); err != nil {
		t.Fatal(err)
	}
	return a, h
}

func apply(t *testing.T, a *Addon, p *ssotest.Provider, edit func(map[string]any)) {
	t.Helper()
	// Adapted: the SSO is closed by default (owner's decision, 2026-11-26),
	// so the settings of the tests accept the fake provider's domain.
	s := map[string]any{"issuer": p.Issuer, "clientId": p.ClientID, "caCert": p.CA(),
		"allowedDomains": []string{"example.org"}}
	if edit != nil {
		edit(s)
	}
	raw, _ := json.Marshal(s)
	if err := a.Apply(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
}

// login is one sign-in as the core runs it: Begin with what the core drew,
// the browser at the provider, then Finish with the kept verifier and
// nonce (finish may change them).
func login(t *testing.T, a *Addon, p *ssotest.Provider, finish func(*addon.LoginFinish)) (addon.Identity, error) {
	t.Helper()
	ctx := context.Background()
	verifier := "verifier-" + strings.Repeat("x", 40)
	sum := sha256.Sum256([]byte(verifier))
	ls := addon.LoginStart{State: "state-1", Nonce: "nonce-1",
		Challenge: base64.RawURLEncoding.EncodeToString(sum[:]), RedirectURL: callbackURL}
	authURL, err := a.Begin(ctx, ls)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	code, state := p.Authorize(t, authURL)
	if state != ls.State || code == "" {
		t.Fatalf("the provider sent back state %q, code %q", state, code)
	}
	f := addon.LoginFinish{Code: code, Verifier: verifier, Nonce: ls.Nonce, RedirectURL: callbackURL}
	if finish != nil {
		finish(&f)
	}
	return a.Finish(ctx, f)
}

func wantRefused(t *testing.T, id addon.Identity, err error) {
	t.Helper()
	t.Logf("refused: %v", err)
	if err == nil {
		t.Fatalf("signed in as %+v", id)
	}
	if errors.Is(err, addon.ErrDirectoryUnavailable) {
		t.Fatalf("refused as unavailable (not counted): %v", err)
	}
}

func TestSSOSignInAtTheProvider(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, nil)
	if a.Issuer() != p.Issuer {
		t.Fatalf("Issuer() = %q", a.Issuer())
	}
	id, err := login(t, a, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := addon.Identity{Issuer: p.Issuer, Subject: "sub-alex", Nonce: "nonce-1", Username: "alex",
		DisplayName: "Alex Martin", Email: "alex@example.org", AMR: []string{"pwd", "mfa"}, Allowed: true,
		Claimed: "alex@example.org"}
	if got, _ := json.Marshal(id); string(got) != string(must(json.Marshal(want))) {
		t.Errorf("identity %s, want %s", got, must(json.Marshal(want)))
	}
	// ES256 is an asymmetric algorithm too.
	p.Set(func(p *ssotest.Provider) { p.Signing = ssotest.SignES256 })
	if _, err := login(t, a, p, nil); err != nil {
		t.Errorf("ES256: %v", err)
	}
	if p.Exchanges != 2 {
		t.Errorf("%d codes exchanged, want 2", p.Exchanges)
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

func TestSSOBeginAddress(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, func(s map[string]any) { s["scopes"] = []string{"profile", "groups"} })
	u, err := a.Begin(context.Background(), addon.LoginStart{State: "st", Nonce: "nn", Challenge: "ch", RedirectURL: callbackURL})
	if err != nil {
		t.Fatal(err)
	}
	pu, _ := url.Parse(u)
	q := pu.Query()
	if !strings.HasPrefix(u, p.Issuer+"/authorize?") || q.Get("state") != "st" || q.Get("nonce") != "nn" ||
		q.Get("code_challenge") != "ch" || q.Get("code_challenge_method") != "S256" ||
		q.Get("client_id") != p.ClientID || q.Get("redirect_uri") != callbackURL ||
		q.Get("scope") != "openid profile groups" || q.Get("response_type") != "code" {
		t.Errorf("authorization address %s", u)
	}
	if strings.Contains(u, p.ClientSecret) {
		t.Error("the client secret is in the authorization address")
	}
	if _, err := a.Begin(context.Background(), addon.LoginStart{State: "st", Nonce: "nn", RedirectURL: callbackURL}); err == nil {
		t.Error("Begin without a PKCE challenge")
	}
}

func TestSSOEmailOnlyWhenVerified(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, nil)
	for _, v := range []any{false, "false", nil} {
		p.Set(func(p *ssotest.Provider) {
			p.Edit = func(c map[string]any) { c["email_verified"] = v; delete(c, "preferred_username") }
		})
		id, err := login(t, a, p, nil)
		if err != nil || id.Email != "" || id.Username != "" {
			t.Errorf("email_verified %v: %+v, %v", v, id, err)
		}
	}
	p.Set(func(p *ssotest.Provider) {
		p.Edit = func(c map[string]any) { c["email_verified"] = "true"; delete(c, "preferred_username") }
	})
	if id, err := login(t, a, p, nil); err != nil || id.Email != "alex@example.org" || id.Username != "alex" {
		t.Errorf("verified email: %+v, %v", id, err)
	}
}

func TestSSORefusesForgedTokens(t *testing.T) {
	cases := map[string]ssotest.Signing{
		"wrong signature":           ssotest.SignOtherKey,
		"alg none":                  ssotest.SignNone,
		"HS256 with the public key": ssotest.SignHS256PublicKey,
	}
	for name, sig := range cases {
		t.Run(name, func(t *testing.T) {
			p := ssotest.New(t)
			a, _ := started(t, p, nil)
			p.Set(func(p *ssotest.Provider) { p.Signing = sig })
			id, err := login(t, a, p, nil)
			wantRefused(t, id, err)
		})
	}
}

func TestSSORefusesWrongClaims(t *testing.T) {
	now := time.Now()
	cases := map[string]func(c map[string]any){
		"other issuer":                 func(c map[string]any) { c["iss"] = "https://evil.example" },
		"issuer with a trailing slash": func(c map[string]any) { c["iss"] = c["iss"].(string) + "/" },
		"audience absent":              func(c map[string]any) { c["aud"] = "another-client" },
		"no audience":                  func(c map[string]any) { delete(c, "aud") },
		"several audiences, no azp":    func(c map[string]any) { c["aud"] = []string{"orrby", "another-client"} },
		"azp of another client": func(c map[string]any) {
			c["aud"] = []string{"orrby", "another-client"}
			c["azp"] = "another-client"
		},
		"azp alone wrong":   func(c map[string]any) { c["azp"] = "another-client" },
		"expired":           func(c map[string]any) { c["exp"] = now.Add(-time.Minute).Unix() },
		"issued in future":  func(c map[string]any) { c["iat"] = now.Add(10 * time.Minute).Unix() },
		"no iat":            func(c map[string]any) { delete(c, "iat") },
		"nonce of another":  func(c map[string]any) { c["nonce"] = "nonce-2" },
		"no nonce":          func(c map[string]any) { delete(c, "nonce") },
		"no subject":        func(c map[string]any) { c["sub"] = "" },
		"subject with a NL": func(c map[string]any) { c["sub"] = "a\nb" },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			p := ssotest.New(t)
			a, _ := started(t, p, nil)
			p.Set(func(p *ssotest.Provider) { p.Edit = edit })
			id, err := login(t, a, p, nil)
			wantRefused(t, id, err)
		})
	}
	// Several audiences with azp = the client id: accepted.
	p := ssotest.New(t)
	a, _ := started(t, p, nil)
	p.Set(func(p *ssotest.Provider) {
		p.Edit = func(c map[string]any) { c["aud"] = []string{"orrby", "another-client"}; c["azp"] = "orrby" }
	})
	if _, err := login(t, a, p, nil); err != nil {
		t.Errorf("azp = client id: %v", err)
	}
	// A short clock skew is tolerated.
	p.Set(func(p *ssotest.Provider) {
		p.Edit = func(c map[string]any) { c["exp"] = time.Now().Add(-10 * time.Second).Unix() }
	})
	if _, err := login(t, a, p, nil); err != nil {
		t.Errorf("expired 10 s ago: %v", err)
	}
}

func TestSSORefusesWrongCallback(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, nil)
	// The nonce the core kept is not the token's.
	id, err := login(t, a, p, func(f *addon.LoginFinish) { f.Nonce = "nonce-of-another-sign-in" })
	wantRefused(t, id, err)
	// A wrong PKCE verifier: the provider refuses the code.
	id, err = login(t, a, p, func(f *addon.LoginFinish) { f.Verifier = "verifier-of-another-sign-in" + strings.Repeat("y", 30) })
	wantRefused(t, id, err)
	if p.BadPKCE != 1 {
		t.Errorf("the provider saw %d wrong verifiers, want 1", p.BadPKCE)
	}
	// A replayed code.
	var code string
	if _, err := login(t, a, p, func(f *addon.LoginFinish) { code = f.Code }); err != nil {
		t.Fatal(err)
	}
	id, err = a.Finish(context.Background(), addon.LoginFinish{Code: code, Verifier: "verifier-" + strings.Repeat("x", 40),
		Nonce: "nonce-1", RedirectURL: callbackURL})
	wantRefused(t, id, err)
	// Another redirect address than the one given to the provider.
	id, err = login(t, a, p, func(f *addon.LoginFinish) { f.RedirectURL = "https://evil.example/cb" })
	wantRefused(t, id, err)
}

func TestSSOAccessGroup(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, func(s map[string]any) { s["accessGroup"] = "orrby-users" })
	if id, err := login(t, a, p, nil); err != nil || !id.Allowed {
		t.Errorf("member: %+v, %v", id, err)
	}
	for name, groups := range map[string]any{"absent": nil, "other groups": []string{"staff"}, "a prefix": "orrby-users-old"} {
		p.Set(func(p *ssotest.Provider) {
			p.Edit = func(c map[string]any) {
				if groups == nil {
					delete(c, "groups")
				} else {
					c["groups"] = groups
				}
			}
		})
		if id, err := login(t, a, p, nil); err != nil || id.Allowed {
			t.Errorf("%s: %+v, %v", name, id, err)
		}
	}
	// A claim of another name, holding one string.
	apply(t, a, p, func(s map[string]any) { s["accessGroup"] = "orrby-users"; s["groupsClaim"] = "roles" })
	p.Set(func(p *ssotest.Provider) { p.Edit = func(c map[string]any) { c["roles"] = "orrby-users" } })
	if id, err := login(t, a, p, nil); err != nil || !id.Allowed {
		t.Errorf("roles claim: %+v, %v", id, err)
	}
}

func TestSSOProviderReachedOverHTTPSOnly(t *testing.T) {
	// An http:// issuer cannot be saved.
	if _, err := ParseSettings([]byte(`{"issuer":"http://idp.example","clientId":"orrby"}`)); !hasKey(err, keyIssuerHTTPS) {
		t.Errorf("http issuer: %v", err)
	}
	// Discovery that sends Orrby to http:// endpoints.
	p := ssotest.New(t)
	a, h := started(t, p, nil)
	p.Set(func(p *ssotest.Provider) { p.HTTPEndpoints = true })
	_, err := a.Begin(context.Background(), addon.LoginStart{State: "s", Nonce: "n", Challenge: "c", RedirectURL: callbackURL})
	if !errors.Is(err, addon.ErrDirectoryUnavailable) {
		t.Errorf("Begin with http endpoints: %v", err)
	}
	if rep := a.probe(context.Background(), h, a.settings); rep.OK || rep.Problems[0] != ProblemNotHTTPS {
		t.Errorf("Test with http endpoints: %+v", rep)
	}
}

func TestSSOUnknownCA(t *testing.T) {
	p := ssotest.New(t)
	a, h := started(t, p, func(s map[string]any) { delete(s, "caCert") })
	_, err := a.Begin(context.Background(), addon.LoginStart{State: "s", Nonce: "n", Challenge: "c", RedirectURL: callbackURL})
	if !errors.Is(err, addon.ErrDirectoryUnavailable) {
		t.Errorf("Begin with an unknown CA: %v", err)
	}
	rep := a.probe(context.Background(), h, a.settings)
	if rep.OK || rep.Problems[0] != ProblemCertificate || rep.Certificate == nil || rep.Certificate.NotAfter.IsZero() {
		t.Errorf("Test with an unknown CA: %+v", rep)
	}
	if err := a.Test(context.Background(), must(json.Marshal(map[string]any{"issuer": p.Issuer, "clientId": "orrby", "allowedDomains": []string{"example.org"}}))); !hasKey(err, ProblemCertificate) {
		t.Errorf("Test: %v", err)
	}
}

func TestSSODiscoveryIssuerExact(t *testing.T) {
	p := ssotest.New(t)
	a, h := started(t, p, nil)
	p.Set(func(p *ssotest.Provider) { p.DocIssuer = p.Issuer + "/" })
	if _, err := a.Begin(context.Background(), addon.LoginStart{State: "s", Nonce: "n", Challenge: "c", RedirectURL: callbackURL}); err == nil {
		t.Error("Begin with a discovery document of another issuer")
	}
	if rep := a.probe(context.Background(), h, a.settings); rep.OK || rep.Problems[0] != ProblemIssuer {
		t.Errorf("Test: %+v", rep)
	}
}

func TestSSOTestSaysWhatIsMissing(t *testing.T) {
	p := ssotest.New(t)
	a, h := started(t, p, nil)
	if rep := a.probe(context.Background(), h, a.settings); !rep.OK || rep.Endpoints == nil || rep.Endpoints.Token != p.Issuer+"/token" {
		t.Errorf("a working provider: %+v", rep)
	}
	if err := a.DeleteClientSecret(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rep := a.probe(context.Background(), h, a.settings); rep.OK || rep.Problems[0] != ProblemNoSecret {
		t.Errorf("no secret: %+v", rep)
	}
	if a.Issuer() != "" {
		t.Error("Issuer() without a client secret: the core would start sign-ins")
	}
	if rep := a.probe(context.Background(), h, Settings{}); rep.OK || rep.Problems[0] != ProblemNotConfigured {
		t.Errorf("nothing set: %+v", rep)
	}
}

func TestSSOIssuerChangeErasesTheSecret(t *testing.T) {
	p := ssotest.New(t)
	other := ssotest.New(t)
	a, h := started(t, p, nil)
	apply(t, a, p, func(s map[string]any) { s["buttonLabel"] = "Entra ID" })
	if a.Issuer() != p.Issuer || a.ButtonLabel() != "Entra ID" {
		t.Fatal("the same issuer lost the secret")
	}
	apply(t, a, other, nil)
	if a.Issuer() != "" {
		t.Error("the secret given for another issuer is still used")
	}
	if _, err := h.Secrets().Get(context.Background(), secretField); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("the secret is still in the vault: %v", err)
	}
	// Back to the first issuer: the secret is gone for good.
	apply(t, a, p, nil)
	if a.Issuer() != "" {
		t.Error("the secret came back")
	}
	if _, err := a.Begin(context.Background(), addon.LoginStart{State: "s", Nonce: "n", Challenge: "c", RedirectURL: callbackURL}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Finish(context.Background(), addon.LoginFinish{Code: "c", Verifier: "v", Nonce: "n", RedirectURL: callbackURL}); !errors.Is(err, addon.ErrDirectoryUnavailable) {
		t.Errorf("Finish without a secret: %v", err)
	}
}

func TestSSOStoppedAddon(t *testing.T) {
	p := ssotest.New(t)
	a, _ := started(t, p, nil)
	_ = a.Stop(context.Background())
	if a.Issuer() != "" {
		t.Error("a stopped addon still has an issuer")
	}
	if _, err := a.Begin(context.Background(), addon.LoginStart{State: "s", Nonce: "n", Challenge: "c", RedirectURL: callbackURL}); !errors.Is(err, addon.ErrDirectoryUnavailable) {
		t.Errorf("Begin: %v", err)
	}
}

func TestSSORoutes(t *testing.T) {
	p := ssotest.New(t)
	a, h := started(t, p, nil)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body)))
		return rec
	}
	rec := do(http.MethodGet, "/status", "")
	if rec.Code != http.StatusOK || rec.Body.String() != `{"configured":true,"secretSet":true,"ready":true,"open":false,"caExpired":false,"lastError":null}`+"\n" {
		t.Errorf("status %d %s", rec.Code, rec.Body)
	}
	if rec := do(http.MethodPut, "/secret", `{"secret":"new-s3cret"}`); rec.Code != http.StatusNoContent {
		t.Errorf("PUT secret %d", rec.Code)
	}
	if rec := do(http.MethodPut, "/secret", `{"secret":""}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("empty secret %d", rec.Code)
	}
	rec = do(http.MethodPost, "/test", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "s3cret") || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Errorf("test %d %s", rec.Code, rec.Body)
	}
	if rec := do(http.MethodDelete, "/secret", ""); rec.Code != http.StatusNoContent || a.Issuer() != "" {
		t.Errorf("DELETE secret %d", rec.Code)
	}
	h.CallerID = 2
	if rec := do(http.MethodGet, "/status", ""); rec.Code != http.StatusForbidden {
		t.Errorf("status for a non-admin: %d", rec.Code)
	}
	if rec := do(http.MethodPut, "/secret", `{"secret":"x"}`); rec.Code != http.StatusForbidden {
		t.Errorf("PUT secret for a non-admin: %d", rec.Code)
	}
}

func hasKey(err error, key string) bool {
	var fe *addon.FieldError
	if !errors.As(err, &fe) {
		return false
	}
	if fe.Key == key {
		return true
	}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range j.Unwrap() {
			if hasKey(e, key) {
				return true
			}
		}
	}
	return false
}

// The forged-token tests pass even with HS256 or none in the list: go-jose
// refuses "none" and an HMAC with an RSA key on its own. The list itself is
// the first guard, checked here.
func TestSSOSigningAlgorithmsAreAsymmetric(t *testing.T) {
	for _, alg := range signingAlgs {
		if len(alg) != 5 || !strings.Contains("RS ES PS", alg[:2]) {
			t.Errorf("ID tokens may be signed with %q", alg)
		}
	}
}
