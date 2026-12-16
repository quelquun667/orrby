// Package ssotest is a fake OpenID Connect provider for the tests of the
// sso addon and of the core's SSO routes: a TLS server with keys generated
// in the test, single-use codes, PKCE S256 required, and knobs to hand out
// broken ID tokens. It is imported by tests only.
package ssotest

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// Signing is how the provider signs its ID tokens.
type Signing int

// The ways to sign an ID token.
const (
	// SignRS256 signs with the RSA key of the key set.
	SignRS256 Signing = iota
	// SignES256 signs with the P-256 key of the key set.
	SignES256
	// SignNone sends an unsigned token ("alg": "none").
	SignNone
	// SignHS256PublicKey signs with HMAC-SHA256 keyed by the RSA public
	// key's PEM (the classic confusion attack).
	SignHS256PublicKey
	// SignOtherKey signs with an RSA key that is not in the key set,
	// under the key set's key id.
	SignOtherKey
	// SignRetired signs with the RSA key Rotate took out of the key set,
	// under its old key id.
	SignRetired
)

// Provider is a fake OpenID Connect provider.
type Provider struct {
	Server       *httptest.Server
	Issuer       string
	ClientID     string
	ClientSecret string

	mu sync.Mutex
	// Signing is how the next ID tokens are signed.
	Signing Signing
	// Subject is the sub of the next ID tokens.
	Subject string
	// TID and OID are the tid and oid claims of the next ID tokens, as
	// Entra ID sends them; "" leaves the claim out (the default).
	TID, OID string
	// RawTID and RawOID, when not nil, are sent as the tid and oid claims
	// as they are (a number, a list: a claim of another type), in place of
	// TID and OID.
	RawTID, RawOID any
	// Edit changes the claims of the next ID tokens before they are signed.
	Edit func(claims map[string]any)
	// DocIssuer is the issuer the discovery document states ("": Issuer).
	DocIssuer string
	// HTTPEndpoints makes discovery list http:// endpoints.
	HTTPEndpoints bool
	// Padding adds that many bytes to the discovery document and the key
	// set (an answer far too large).
	Padding int
	// Exchanges counts the codes exchanged; BadPKCE the exchanges refused
	// for a wrong verifier; KeyFetches the reads of the key set.
	Exchanges, BadPKCE, KeyFetches int

	rsaKey, otherKey *rsa.PrivateKey
	// rsaKid is the key id of rsaKey; retired and retiredKid the RSA key
	// Rotate took out of the key set.
	rsaKid     string
	retired    *rsa.PrivateKey
	retiredKid string
	rotations  int
	ecKey      *ecdsa.PrivateKey
	grants     map[string]*grant
	used       map[string]bool
}

type grant struct {
	redirect, challenge, nonce string
}

// New starts a provider, closed at the end of the test.
func New(t testing.TB) *Provider {
	t.Helper()
	rk, err1 := rsa.GenerateKey(rand.Reader, 2048)
	ok, err2 := rsa.GenerateKey(rand.Reader, 2048)
	ek, err3 := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err1 != nil || err2 != nil || err3 != nil {
		t.Fatal(err1, err2, err3)
	}
	p := &Provider{ClientID: "orrby", ClientSecret: "s3cret-for-tests", Subject: "sub-alex",
		rsaKey: rk, rsaKid: "rsa", otherKey: ok, ecKey: ek, grants: map[string]*grant{}, used: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /authorize", p.authorize)
	mux.HandleFunc("POST /token", p.token)
	mux.HandleFunc("GET /jwks", p.jwks)
	// The same endpoints under /<tid>/v2.0, the shape of an Entra ID issuer
	// (see UseTenantPath).
	mux.HandleFunc("GET /{tid}/v2.0/.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /{tid}/v2.0/authorize", p.authorize)
	mux.HandleFunc("POST /{tid}/v2.0/token", p.token)
	mux.HandleFunc("GET /{tid}/v2.0/jwks", p.jwks)
	p.Server = httptest.NewTLSServer(mux)
	p.Issuer = p.Server.URL
	t.Cleanup(p.Server.Close)
	return p
}

// UseTenantPath gives the provider the issuer of an Entra ID tenant,
// <server>/<tid>/v2.0, as the real one has: the tid is in the issuer.
func (p *Provider) UseTenantPath(tid string) {
	p.Issuer = p.Server.URL + "/" + tid + "/v2.0"
}

// Set changes the provider's knobs under its lock.
func (p *Provider) Set(f func(p *Provider)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
}

// Rotate replaces the RSA signing key with a new one under a new key id:
// the old key leaves the key set (SignRetired still signs with it).
func (p *Provider) Rotate(t testing.TB) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rotations++
	p.retired, p.retiredKid = p.rsaKey, p.rsaKid
	p.rsaKey, p.rsaKid = k, fmt.Sprintf("rsa-%d", p.rotations)
}

// padding is p.Padding bytes; p.mu is held.
func (p *Provider) padding() string { return strings.Repeat("x", p.Padding) }

// CA is the PEM of the server's self-signed certificate, to trust it.
func (p *Provider) CA() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: p.Server.Certificate().Raw}))
}

// Authorize plays the browser at the provider: it opens authURL, the
// person consents, and it returns the code and state sent back.
func (p *Provider) Authorize(t testing.TB, authURL string) (code, state string) {
	t.Helper()
	c := p.Server.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, authURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("the provider answered %d to %s", resp.StatusCode, authURL)
	}
	u, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("code"), u.Query().Get("state")
}

func (p *Provider) endpoint(path string) string {
	if p.HTTPEndpoints {
		return "http://" + strings.TrimPrefix(p.Issuer, "https://") + path
	}
	return p.Issuer + path
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	iss := p.DocIssuer
	if iss == "" {
		iss = p.Issuer
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"x_padding":                             p.padding(),
		"issuer":                                iss,
		"authorization_endpoint":                p.endpoint("/authorize"),
		"token_endpoint":                        p.endpoint("/token"),
		"jwks_uri":                              p.endpoint("/jwks"),
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256", "ES256"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
	})
}

func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("response_type") != "code" || q.Get("client_id") != p.ClientID || q.Get("redirect_uri") == "" ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" {
		http.Error(w, "bad authorization request", http.StatusBadRequest)
		return
	}
	code := random()
	p.mu.Lock()
	p.grants[code] = &grant{redirect: q.Get("redirect_uri"), challenge: q.Get("code_challenge"), nonce: q.Get("nonce")}
	p.mu.Unlock()
	back := q.Get("redirect_uri") + "?" + url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
	http.Redirect(w, r, back, http.StatusFound) //nolint:gosec // a fake provider in tests: back to the client's redirect_uri
}

func tokenError(w http.ResponseWriter, code string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": code})
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	if r.ParseForm() != nil || r.PostForm.Get("grant_type") != "authorization_code" {
		tokenError(w, "invalid_request")
		return
	}
	id, secret, basic := r.BasicAuth()
	if basic {
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
	} else {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != p.ClientID || !hmac.Equal([]byte(secret), []byte(p.ClientSecret)) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	code := r.PostForm.Get("code")
	g := p.grants[code]
	if g == nil || p.used[code] {
		tokenError(w, "invalid_grant")
		return
	}
	p.used[code] = true // used once, even when refused below
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
		p.BadPKCE++
		tokenError(w, "invalid_grant")
		return
	}
	if r.PostForm.Get("redirect_uri") != g.redirect {
		tokenError(w, "invalid_grant")
		return
	}
	p.Exchanges++
	now := time.Now()
	claims := map[string]any{
		"iss": p.Issuer, "sub": p.Subject, "aud": p.ClientID,
		"exp": now.Add(5 * time.Minute).Unix(), "iat": now.Unix(), "nonce": g.nonce,
		"name": "Alex Martin", "preferred_username": "alex@example.org",
		"email": "alex@example.org", "email_verified": true,
		"groups": []string{"orrby-users", "staff"}, "amr": []string{"pwd", "mfa"},
	}
	setClaim(claims, "tid", p.TID, p.RawTID)
	setClaim(claims, "oid", p.OID, p.RawOID)
	if p.Edit != nil {
		p.Edit(claims)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": random(), "token_type": "Bearer", "expires_in": 300, "id_token": p.sign(claims),
	})
}

// setClaim sets claims[name] to raw when it is not nil, else to value
// when it is not "".
func setClaim(claims map[string]any, name, value string, raw any) {
	switch {
	case raw != nil:
		claims[name] = raw
	case value != "":
		claims[name] = value
	}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (p *Provider) jwks(w http.ResponseWriter, _ *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.KeyFetches++
	pub := p.rsaKey.PublicKey
	ec := p.ecKey.PublicKey
	ecb, _ := ec.Bytes() // 0x04 || X || Y
	writeJSON(w, http.StatusOK, map[string]any{"x_padding": p.padding(), "keys": []map[string]string{
		{"kty": "RSA", "kid": p.rsaKid, "use": "sig", "alg": "RS256",
			"n": b64(pub.N.Bytes()), "e": b64(big.NewInt(int64(pub.E)).Bytes())},
		{"kty": "EC", "kid": "ec", "use": "sig", "alg": "ES256", "crv": "P-256",
			"x": b64(ecb[1:33]), "y": b64(ecb[33:65])},
	}})
}

// sign builds a compact JWT of claims, as p.Signing says.
func (p *Provider) sign(claims map[string]any) string {
	alg, kid := "RS256", p.rsaKid
	switch p.Signing {
	case SignRetired:
		kid = p.retiredKid
	case SignES256:
		alg, kid = "ES256", "ec"
	case SignNone:
		alg = "none"
	case SignHS256PublicKey:
		alg = "HS256"
	}
	h, _ := json.Marshal(map[string]string{"alg": alg, "kid": kid, "typ": "JWT"})
	c, _ := json.Marshal(claims)
	input := b64(h) + "." + b64(c)
	sum := sha256.Sum256([]byte(input))
	var sig []byte
	switch p.Signing {
	case SignRS256:
		sig, _ = rsa.SignPKCS1v15(rand.Reader, p.rsaKey, crypto.SHA256, sum[:])
	case SignOtherKey:
		sig, _ = rsa.SignPKCS1v15(rand.Reader, p.otherKey, crypto.SHA256, sum[:])
	case SignRetired:
		sig, _ = rsa.SignPKCS1v15(rand.Reader, p.retired, crypto.SHA256, sum[:])
	case SignES256:
		r, s, _ := ecdsa.Sign(rand.Reader, p.ecKey, sum[:])
		sig = make([]byte, 64)
		r.FillBytes(sig[:32])
		s.FillBytes(sig[32:])
	case SignHS256PublicKey:
		der, _ := x509.MarshalPKIXPublicKey(&p.rsaKey.PublicKey)
		m := hmac.New(sha256.New, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
		m.Write([]byte(input))
		sig = m.Sum(nil)
	case SignNone:
	}
	return input + "." + b64(sig)
}

func random() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return b64(b)
}
