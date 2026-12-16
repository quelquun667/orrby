package sso

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/quelquun667/orrby/internal/addon"
)

// signingAlgs are the only algorithms an ID token may be signed with: the
// asymmetric ones. Never "none", never HS* (a token signed with the
// provider's public key as an HMAC key would pass otherwise).
var signingAlgs = []string{
	oidc.RS256, oidc.RS384, oidc.RS512,
	oidc.ES256, oidc.ES384, oidc.ES512,
	oidc.PS256, oidc.PS384, oidc.PS512,
}

// clockSkew is the tolerance on the token's expiry and issue time.
const clockSkew = 30 * time.Second

// httpTimeout bounds each call to the provider, its answer read whole.
const httpTimeout = 10 * time.Second

// maxAnswerBytes bounds every answer of the provider: discovery document,
// key set, token (owner's decision, 2026-11-26).
const maxAnswerBytes = 1 << 20

// errTooLarge: an answer of the provider is larger than maxAnswerBytes.
var errTooLarge = errors.New("sso: the provider's answer is larger than 1 MiB")

// boundedTransport cuts every answer's body at maxAnswerBytes: reading
// past it is errTooLarge. go-oidc reads the discovery document and the key
// set with io.ReadAll, so the client it is given bounds them here.
type boundedTransport struct{ next http.RoundTripper }

func (t boundedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	resp.Body = &boundedBody{rc: resp.Body, left: maxAnswerBytes}
	return resp, nil
}

type boundedBody struct {
	rc   io.ReadCloser
	left int64
}

func (b *boundedBody) Read(p []byte) (int, error) {
	if b.left <= 0 {
		var one [1]byte
		n, err := b.rc.Read(one[:])
		if n > 0 {
			return 0, errTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.rc.Read(p)
	b.left -= int64(n)
	return n, err
}

func (b *boundedBody) Close() error { return b.rc.Close() }

// discoveryTTL is how long a discovery document is kept.
const discoveryTTL = time.Hour

// errRefused wraps every reason an answer of the provider is refused; it is
// not ErrDirectoryUnavailable, so the core counts it as a failed sign-in.
var errRefused = errors.New("sso: refused")

func refused(format string, a ...any) error {
	return refusedFor(addon.SSORefusalTokenInvalid, format, a...)
}

// refusedFor is a refusal with its reason (an addon.SSORefusal* code).
func refusedFor(reason, format string, a ...any) error {
	return &addon.LoginRefused{Reason: reason, Err: fmt.Errorf("%w: %s", errRefused, fmt.Sprintf(format, a...))}
}

func unavailable(err error) error {
	return fmt.Errorf("%w: %w", addon.ErrDirectoryUnavailable, err)
}

// errNotHTTPS: the provider sent Orrby to an address that is not https://.
var errNotHTTPS = errors.New("sso: the provider's address is not https://")

// newClient is the HTTP client to the provider: the system's roots plus
// the settings' CA, TLS 1.2 at least, never InsecureSkipVerify, no
// redirect to anything but https://, each answer at most 1 MiB, read
// whole within 10 s. The CA's dates are not checked here: TLS checks the
// chain at clock's time, so a CA that expired makes the provider
// unreachable, not the addon broken.
func newClient(s Settings, clock func() time.Time) (*http.Client, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if s.CACert != "" {
		certs, err := ParseCA(s.CACert, time.Time{})
		if err != nil {
			return nil, err
		}
		for _, c := range certs {
			pool.AddCert(c)
		}
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool, Time: clock}
	return &http.Client{
		Timeout:   httpTimeout,
		Transport: boundedTransport{next: tr},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" {
				return errNotHTTPS
			}
			if len(via) >= 3 {
				return errors.New("sso: too many redirects")
			}
			return nil
		},
	}, nil
}

// metadata is what Orrby reads of the discovery document, on top of what
// go-oidc reads.
type metadata struct {
	AuthURL  string   `json:"authorization_endpoint"`
	TokenURL string   `json:"token_endpoint"`
	JWKSURL  string   `json:"jwks_uri"`
	Algs     []string `json:"id_token_signing_alg_values_supported"`
	PKCE     []string `json:"code_challenge_methods_supported"`
}

// The problems of a discovery, as message keys (SsoTestProblem in
// web/src/lib/api/types.ts).
const (
	ProblemNotConfigured = "addon_sso_test_not_configured"
	ProblemUnreachable   = "addon_sso_test_unreachable"
	ProblemCertificate   = "addon_sso_test_certificate"
	ProblemDiscovery     = "addon_sso_test_discovery"
	ProblemIssuer        = "addon_sso_test_issuer_mismatch"
	ProblemNotHTTPS      = "addon_sso_test_not_https"
	ProblemAlgorithms    = "addon_sso_test_algorithms"
	ProblemNoS256        = "addon_sso_test_no_s256"
	ProblemKeys          = "addon_sso_test_keys"
	ProblemNoSecret      = "addon_sso_test_no_secret" //nolint:gosec // a message key, not a credential
	// ProblemOpen: neither an access group nor accepted domains, so nobody
	// can sign in.
	ProblemOpen = "addon_sso_test_open"
)

// WarningGroupsScope is the warning of "Test" for an access group without
// the "groups" scope (SsoTestWarning in web/src/lib/api/types.ts). Dex,
// Keycloak and Authentik send the groups only when asked; Entra ID sends
// them without the scope when the application is set for it.
const WarningGroupsScope = "addon_sso_test_warn_groups_scope"

// warningsOf are the settings' doubts that do not stop a sign-in from
// working in some providers. Pure.
func warningsOf(s Settings) []string {
	w := []string{}
	if s.AccessGroup != "" && !slices.Contains(s.Scopes, "groups") {
		w = append(w, WarningGroupsScope)
	}
	return w
}

// discoveryError is a failed discovery, with the problem's key and, for a
// certificate Orrby does not trust, what the provider presented.
type discoveryError struct {
	Problem string
	Cert    *CertInfo
	err     error
}

func (e *discoveryError) Error() string { return "sso: discovery: " + e.Problem + ": " + e.err.Error() }
func (e *discoveryError) Unwrap() error { return e.err }

// CertInfo describes the certificate the provider presented, for the admin
// to import the right CA.
type CertInfo struct {
	Subject  string    `json:"subject"`
	Issuer   string    `json:"issuer"`
	Names    []string  `json:"names"`
	NotAfter time.Time `json:"notAfter"`
}

// discovered is a provider found by discovery.
type discovered struct {
	p    *oidc.Provider
	meta metadata
	at   time.Time
}

// discover reads the provider's discovery document for s, checks that the
// issuer it states is s.Issuer byte for byte (go-oidc, never
// InsecureIssuerURLContext) and that every endpoint is https://.
func discover(ctx context.Context, s Settings, client *http.Client, now time.Time) (*discovered, error) {
	p, err := oidc.NewProvider(oidc.ClientContext(ctx, client), s.Issuer)
	if err != nil {
		return nil, classify(err)
	}
	var m metadata
	if err := p.Claims(&m); err != nil {
		return nil, &discoveryError{Problem: ProblemDiscovery, err: err}
	}
	for _, u := range []string{m.AuthURL, m.TokenURL, m.JWKSURL} {
		if !strings.HasPrefix(u, "https://") {
			return nil, &discoveryError{Problem: ProblemNotHTTPS, err: errNotHTTPS}
		}
	}
	if len(m.Algs) > 0 && !slices.ContainsFunc(m.Algs, func(a string) bool { return slices.Contains(signingAlgs, a) }) {
		return nil, &discoveryError{Problem: ProblemAlgorithms, err: errors.New("no supported signing algorithm")}
	}
	return &discovered{p: p, meta: m, at: now}, nil
}

// classify turns an error of go-oidc's discovery into a problem.
func classify(err error) *discoveryError {
	var cv *tls.CertificateVerificationError
	if errors.As(err, &cv) {
		e := &discoveryError{Problem: ProblemCertificate, err: err}
		if len(cv.UnverifiedCertificates) > 0 {
			c := cv.UnverifiedCertificates[0]
			names := slices.Clone(c.DNSNames)
			for _, ip := range c.IPAddresses {
				names = append(names, ip.String())
			}
			e.Cert = &CertInfo{Subject: c.Subject.String(), Issuer: c.Issuer.String(), Names: names, NotAfter: c.NotAfter}
		}
		return e
	}
	var ua x509.UnknownAuthorityError
	var hn x509.HostnameError
	var inv x509.CertificateInvalidError
	if errors.As(err, &ua) || errors.As(err, &hn) || errors.As(err, &inv) {
		return &discoveryError{Problem: ProblemCertificate, err: err}
	}
	if errors.Is(err, errNotHTTPS) {
		return &discoveryError{Problem: ProblemNotHTTPS, err: err}
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return &discoveryError{Problem: ProblemUnreachable, err: err}
	}
	if strings.Contains(err.Error(), "did not match the issuer") {
		return &discoveryError{Problem: ProblemIssuer, err: err}
	}
	return &discoveryError{Problem: ProblemDiscovery, err: err}
}

// claims are the ID token's claims Orrby reads, on top of go-oidc's.
type claims struct {
	Nonce         string          `json:"nonce"`
	AZP           string          `json:"azp"`
	Name          string          `json:"name"`
	Email         string          `json:"email"`
	EmailVerified json.RawMessage `json:"email_verified"`
	AMR           []string        `json:"amr"`
	AuthTime      json.RawMessage `json:"auth_time"`
}

// authTimeOf reads the auth_time claim (seconds since the epoch, a JSON
// number); the zero time when it is absent, not a number or out of range.
func authTimeOf(raw json.RawMessage) time.Time {
	var n float64
	if len(raw) == 0 || json.Unmarshal(raw, &n) != nil || n <= 0 || n > 1e11 {
		return time.Time{}
	}
	return time.Unix(int64(n), 0)
}

// checkToken applies the checks go-oidc leaves to the client, on a token
// whose signature, algorithm, issuer, audience (the client id among them)
// and expiry it checked: the issuer again, byte for byte (go-oidc lets one
// provider off), nonce (constant time), azp (present with several
// audiences, and then the client id), an issue time that is not in the
// future, a subject.
// Then it reads the identity. Pure.
func checkToken(s Settings, tok *oidc.IDToken, c claims, all map[string]any, nonce string, now time.Time) (addon.Identity, error) {
	if tok.Issuer != s.Issuer {
		return addon.Identity{}, refused("issuer %q", tok.Issuer)
	}
	if len(tok.Audience) > 1 && c.AZP == "" {
		return addon.Identity{}, refused("several audiences without azp")
	}
	if c.AZP != "" && c.AZP != s.ClientID {
		return addon.Identity{}, refused("azp is not the client id")
	}
	if nonce == "" || subtle.ConstantTimeCompare([]byte(tok.Nonce), []byte(nonce)) != 1 {
		return addon.Identity{}, refused("nonce")
	}
	if tok.IssuedAt.IsZero() || tok.IssuedAt.After(now.Add(clockSkew)) {
		return addon.Identity{}, refused("issued in the future or without iat")
	}
	if tok.Subject == "" || len(tok.Subject) > 255 || hasControl(tok.Subject) {
		return addon.Identity{}, refused("subject")
	}
	if g, ok := all[s.GroupsClaim]; ok && s.AccessGroup != "" && !isStrings(g) {
		return addon.Identity{}, refusedFor(addon.SSORefusalClaimType, "the %s claim is not a list of strings", s.GroupsClaim)
	}
	id := addon.Identity{
		Issuer:      tok.Issuer,
		Subject:     tok.Subject,
		Nonce:       tok.Nonce,
		DisplayName: c.Name,
		AMR:         c.AMR,
		AuthTime:    authTimeOf(c.AuthTime),
	}
	if verified(c.EmailVerified) {
		id.Email = c.Email
	}
	id.Username = usernameOf(all, s.UsernameClaim, id.Email, s.AllowedDomains)
	id.TenantID, id.ObjectID = claimID(all["tid"]), claimID(all["oid"])
	id.Claimed = claimedName(all, s.UsernameClaim)
	id.Allowed, id.Refusal = admit(s, all, id)
	return id, nil
}

// maxClaimID bounds the tid and oid claims (an Entra ID GUID has 36).
const maxClaimID = 64

// claimID reads an Entra ID tenant or object id claim (tid, oid): the
// value when it is a string of 1 to maxClaimID bytes without a control
// character, "" otherwise. Never an error: a provider that is not Entra ID
// has neither, and the core then never links by oid. Pure.
func claimID(v any) string {
	s, ok := v.(string)
	if !ok || s == "" || len(s) > maxClaimID || hasControl(s) {
		return ""
	}
	return s
}

// claimedName is Identity.Claimed: the name claim as the provider gives
// it, else the email claim, when a string of 1 to maxClaimed bytes without
// a control character; "" otherwise. Never sub, oid, tid nor a token. Pure.
func claimedName(all map[string]any, nameClaim string) string {
	for _, key := range []string{nameClaim, "email"} {
		if v, ok := all[key].(string); ok && v != "" && len(v) <= maxClaimed && !hasControl(v) {
			return v
		}
	}
	return ""
}

// maxClaimed bounds Identity.Claimed.
const maxClaimed = 128

// admit is the addon's gate, closed by default (owner's decision,
// 2026-11-26): without an access group nor accepted domains nobody gets
// in; with accepted domains, the verified email and a name claim with an
// "@domain" part must be of one of them; with an access group, the groups
// claim must list it. It returns the reason of a refusal. Pure.
func admit(s Settings, all map[string]any, id addon.Identity) (bool, string) {
	if !s.Gated() {
		return false, addon.SSORefusalAccessGroup
	}
	if len(s.AllowedDomains) > 0 {
		if !domainAllowed(s.AllowedDomains, id.Email) {
			return false, addon.SSORefusalDomain
		}
		if v, _ := all[s.UsernameClaim].(string); strings.Contains(v, "@") && !domainAllowed(s.AllowedDomains, v) {
			return false, addon.SSORefusalDomain
		}
	}
	if s.AccessGroup != "" && !slices.Contains(stringsOf(all[s.GroupsClaim]), s.AccessGroup) {
		_, listed := all[s.GroupsClaim]
		if !listed && groupsOverage(all, s.GroupsClaim) {
			return false, addon.SSORefusalGroupsOverage
		}
		if !listed {
			return false, addon.SSORefusalGroupsMissing
		}
		return false, addon.SSORefusalAccessGroup
	}
	return true, ""
}

// domainAllowed reports whether address ("name@domain") has one of the
// domains, compared without case. An empty address never has one.
func domainAllowed(domains []string, address string) bool {
	i := strings.LastIndexByte(address, '@')
	if i < 0 {
		return false
	}
	d := address[i+1:]
	return slices.ContainsFunc(domains, func(a string) bool { return strings.EqualFold(a, d) })
}

// groupsOverage reports whether the provider left the groups claim out
// because the person has too many groups: Entra ID then names it in
// "_claim_names" (to read from Graph) instead of sending it.
func groupsOverage(all map[string]any, claim string) bool {
	names, _ := all["_claim_names"].(map[string]any)
	_, ok := names[claim]
	return ok
}

// isStrings reports whether v is a string or a list of strings.
func isStrings(v any) bool {
	switch t := v.(type) {
	case string:
		return true
	case []any:
		for _, e := range t {
			if _, ok := e.(string); !ok {
				return false
			}
		}
		return true
	}
	return false
}

// verified reads email_verified: true, or "true" (some providers send a
// string). Anything else, absence included, is not verified.
func verified(raw json.RawMessage) bool {
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b
	}
	var s string
	return json.Unmarshal(raw, &s) == nil && s == "true"
}

// usernameOf is the name a new account would get: the claim's value, or
// else the verified email. An "@domain" part is dropped when no accepted
// domain is set (an access group then vouches for the person) or when it
// is one of them; otherwise it stays, and the core refuses the name
// (directory.NormalizeName). The core never finds an account by it.
func usernameOf(all map[string]any, claim, email string, domains []string) string {
	v, _ := all[claim].(string)
	if v == "" {
		v = email
	}
	if i := strings.LastIndexByte(v, '@'); i >= 0 && (len(domains) == 0 || domainAllowed(domains, v)) {
		v = v[:i]
	}
	return v
}

// stringsOf reads a claim that is a list of strings, or one string.
func stringsOf(v any) []string {
	switch t := v.(type) {
	case string:
		return []string{t}
	case []any:
		out := make([]string, 0, len(t))
		for _, e := range t {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}
