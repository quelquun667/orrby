package sso

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
)

// Bounds of the settings.
const (
	maxIssuerBytes   = 512
	maxClientIDBytes = 256
	maxScopes        = 20
	maxScopeBytes    = 64
	maxGroupBytes    = 256
	maxLabelRunes    = 40
	maxCABytes       = 64 << 10
	maxDomains       = 50
	maxDomainBytes   = 253
)

// The message keys of the settings errors (web/messages, SsoSettingsProblem
// in web/src/lib/api/types.ts).
const (
	keyUnknown       = "addon_sso_settings_unknown"
	keyRequired      = "addon_sso_settings_required"
	keyIssuerHTTPS   = "addon_sso_settings_issuer_https"
	keyIssuerInvalid = "addon_sso_settings_issuer_invalid"
	keyScopeInvalid  = "addon_sso_settings_scope_invalid"
	keyClaimInvalid  = "addon_sso_settings_claim_invalid"
	keyCAInvalid     = "addon_sso_settings_ca_invalid"
	keyLabelInvalid  = "addon_sso_settings_label_invalid"
	keyDomainInvalid = "addon_sso_settings_domain_invalid"
	// keyOpen: neither an access group nor accepted domains. Without
	// either, anyone the provider knows could create an account.
	keyOpen = "addon_sso_settings_open"
)

// DefaultScopes are asked when the settings name none.
var DefaultScopes = []string{"openid", "profile", "email"}

// Settings are the component's settings, as stored by the core (SsoSettings
// in web/src/lib/api/types.ts). They hold no secret: the client secret is in
// the vault (addon.sso.client_secret), set through PUT
// /api/v1/addons/sso/secret, never returned, and erased when the issuer
// changes.
type Settings struct {
	// Issuer is the provider's issuer, https:// only, compared byte for
	// byte with the discovery document and the ID tokens.
	Issuer string `json:"issuer"`
	// ClientID is Orrby's client id at the provider.
	ClientID string `json:"clientId"`
	// Scopes are asked at the provider; "openid" is always among them.
	Scopes []string `json:"scopes"`
	// CACert is an optional PEM CA certificate trusted on top of the
	// system's roots (an internal Keycloak). TLS is always checked.
	CACert string `json:"caCert"`
	// UsernameClaim names the claim the name of a new account comes from
	// ("preferred_username" by default); an "@domain" part is dropped.
	UsernameClaim string `json:"usernameClaim"`
	// GroupsClaim names the claim that lists the person's groups
	// ("groups" by default).
	GroupsClaim string `json:"groupsClaim"`
	// AccessGroup, when set, must be one of the values of GroupsClaim for
	// the person to get in. It only lets in: Orrby's groups never come from
	// the provider (plan v0.7 §1.7).
	AccessGroup string `json:"accessGroup"`
	// AllowedDomains, when set, are the only domains a person's verified
	// email may have (compared without case); a person without a verified
	// email is then refused. A name claim's "@domain" part is dropped only
	// for one of these domains. The SSO signs nobody in without an access
	// group or accepted domains (closed by default, owner's decision,
	// 2026-11-26).
	AllowedDomains []string `json:"allowedDomains"`
	// ButtonLabel is the provider's name ("Entra ID"), at most
	// maxLabelRunes characters, without control, format or direction characters (refused):
	// the sign-in page writes "Sign in with Entra ID" or "Se connecter avec
	// Entra ID" from it, in each person's language. Empty: the web app's
	// default text.
	ButtonLabel string `json:"buttonLabel"`
	// LinkedNoPassword: the accounts linked to the provider no longer sign
	// in with a password (#325; owner's decision, 2026-11-27), never a
	// rescue administrator. Off by default, and when absent from stored
	// settings. It holds only while the addon runs and its sign-in is open.
	LinkedNoPassword bool `json:"linkedNoPassword"`
}

// Configured reports whether the settings name a provider: until then the
// addon signs nobody in.
func (s Settings) Configured() bool { return s.Issuer != "" && s.ClientID != "" }

// Gated reports whether the settings restrict who gets in: an access group
// or accepted domains. Without either the addon lets nobody in.
func (s Settings) Gated() bool { return s.AccessGroup != "" || len(s.AllowedDomains) > 0 }

// domainName is one accepted domain, lowercased: labels of letters,
// digits and hyphens.
var domainName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// claimName is the name of a claim.
var claimName = regexp.MustCompile(`^[A-Za-z0-9_:./-]{1,64}$`)

// scopeToken is one OAuth scope (RFC 6749 §3.3: NQCHAR, no space, quote nor
// backslash).
var scopeToken = regexp.MustCompile(`^[\x21\x23-\x5b\x5d-\x7e]+$`)

func (s *Settings) defaults() {
	if len(s.Scopes) == 0 {
		s.Scopes = slices.Clone(DefaultScopes)
	}
	if !slices.Contains(s.Scopes, "openid") {
		s.Scopes = append([]string{"openid"}, s.Scopes...)
	}
	if s.UsernameClaim == "" {
		s.UsernameClaim = "preferred_username"
	}
	if s.GroupsClaim == "" {
		s.GroupsClaim = "groups"
	}
}

// strictness says which rules that depend on more than the text apply.
type strictness struct {
	// caTime: the CA certificate must be valid now. Not for the stored
	// settings: a CA that expired must not stop the addon from starting
	// (TLS refuses its chain anyway, and the status says so).
	caTime bool
	// gate: an access group or accepted domains (Gated). Not for "Test",
	// which says so among its problems, nor for the stored settings, which
	// sign nobody in without (checkToken).
	gate bool
}

// ParseSettings reads sent settings, to save them: empty or {} gives the
// defaults, with no provider (Configured is false). An unknown field, a
// value of the wrong type or out of its bounds is a *addon.FieldError,
// joined when there are several. Settings with a provider need an access
// group or accepted domains. Pure but for the clock.
func ParseSettings(raw json.RawMessage) (Settings, error) {
	return parseSettings(raw, strictness{caTime: true, gate: true})
}

// parseStored reads the stored settings, for Apply: neither the CA's dates
// nor the gate are checked (see strictness).
func parseStored(raw json.RawMessage) (Settings, error) {
	return parseSettings(raw, strictness{})
}

func parseSettings(raw json.RawMessage, strict strictness) (Settings, error) {
	var s Settings
	if len(bytes.TrimSpace(raw)) == 0 {
		s.defaults()
		return s, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return Settings{}, &addon.FieldError{Field: "settings", Key: keyUnknown}
	}
	var errs []error
	bad := func(field, key string) { errs = append(errs, &addon.FieldError{Field: field, Key: key}) }
	str := func(name string, v json.RawMessage, dst *string, limit int, key string) bool {
		if json.Unmarshal(v, dst) != nil || len(*dst) > limit || !utf8.ValidString(*dst) || hasControl(*dst) {
			bad(name, key)
			return false
		}
		*dst = strings.TrimSpace(*dst)
		return true
	}
	for name, v := range fields {
		switch name {
		case "issuer":
			str(name, v, &s.Issuer, maxIssuerBytes, keyIssuerInvalid)
		case "clientId":
			str(name, v, &s.ClientID, maxClientIDBytes, keyUnknown)
		case "scopes":
			if json.Unmarshal(v, &s.Scopes) != nil || len(s.Scopes) > maxScopes {
				bad(name, keyScopeInvalid)
			}
		case "caCert":
			if json.Unmarshal(v, &s.CACert) != nil || len(s.CACert) > maxCABytes {
				bad(name, keyCAInvalid)
			}
		case "usernameClaim":
			str(name, v, &s.UsernameClaim, 64, keyClaimInvalid)
		case "groupsClaim":
			str(name, v, &s.GroupsClaim, 64, keyClaimInvalid)
		case "accessGroup":
			str(name, v, &s.AccessGroup, maxGroupBytes, keyUnknown)
		case "allowedDomains":
			if json.Unmarshal(v, &s.AllowedDomains) != nil || len(s.AllowedDomains) > maxDomains {
				bad(name, keyDomainInvalid)
			}
		case "buttonLabel":
			// Checked before the trim: U+0085 and U+2028 at an edge would
			// vanish in it, and a refused name must say so.
			var raw string
			if json.Unmarshal(v, &raw) == nil && hasInvisible(raw) {
				bad(name, keyLabelInvalid)
			} else if str(name, v, &s.ButtonLabel, 4*maxLabelRunes, keyLabelInvalid) {
				if utf8.RuneCountInString(s.ButtonLabel) > maxLabelRunes {
					bad(name, keyLabelInvalid)
				}
			}
		case "linkedNoPassword":
			if json.Unmarshal(v, &s.LinkedNoPassword) != nil {
				bad(name, keyUnknown)
			}
		default:
			bad(name, keyUnknown)
		}
	}
	if len(errs) > 0 {
		return Settings{}, errors.Join(errs...)
	}
	s.defaults()
	var now time.Time
	if strict.caTime {
		now = time.Now()
	}
	if err := s.check(now, strict.gate); err != nil {
		return Settings{}, err
	}
	return s, nil
}

// check applies the rules that need every field. Settings without issuer
// nor client id (just added, not filled yet) pass: the addon then signs
// nobody in. A zero now skips the CA's dates; gate asks for an access
// group or accepted domains once a provider is set.
func (s *Settings) check(now time.Time, gate bool) error {
	var errs []error
	bad := func(field, key string) { errs = append(errs, &addon.FieldError{Field: field, Key: key}) }
	if s.Issuer != "" {
		if key := CheckIssuer(s.Issuer); key != "" {
			bad("issuer", key)
		}
	}
	switch {
	case s.Issuer == "" && s.ClientID != "":
		bad("issuer", keyRequired)
	case s.Issuer != "" && s.ClientID == "":
		bad("clientId", keyRequired)
	}
	for _, sc := range s.Scopes {
		if len(sc) > maxScopeBytes || !scopeToken.MatchString(sc) {
			bad("scopes", keyScopeInvalid)
			break
		}
	}
	if !claimName.MatchString(s.UsernameClaim) {
		bad("usernameClaim", keyClaimInvalid)
	}
	if !claimName.MatchString(s.GroupsClaim) {
		bad("groupsClaim", keyClaimInvalid)
	}
	if s.CACert != "" {
		if _, err := ParseCA(s.CACert, now); err != nil {
			bad("caCert", keyCAInvalid)
		}
	}
	for i, d := range s.AllowedDomains {
		d = strings.ToLower(strings.TrimSpace(d))
		if len(d) > maxDomainBytes || !domainName.MatchString(d) {
			bad("allowedDomains", keyDomainInvalid)
			break
		}
		s.AllowedDomains[i] = d
	}
	if gate && s.Configured() && !s.Gated() {
		bad("accessGroup", keyOpen)
	}
	return errors.Join(errs...)
}

// CheckIssuer returns "" for an issuer Orrby accepts, or the message key of
// what is wrong: https:// only, with no exception (an http:// issuer would
// let anyone on the path hand Orrby its own keys), a host, no user, query
// nor fragment. Pure.
func CheckIssuer(issuer string) string {
	u, err := url.Parse(issuer)
	switch {
	case err != nil:
		return keyIssuerInvalid
	case !strings.EqualFold(u.Scheme, "https") || !strings.HasPrefix(issuer, "https://"):
		return keyIssuerHTTPS
	case u.Host == "" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		strings.ContainsAny(issuer, "?#"):
		return keyIssuerInvalid
	}
	return ""
}

// ParseCA reads PEM CA certificates: at least one, each a CA and valid at
// now (a zero now skips the dates). Pure.
func ParseCA(text string, now time.Time) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate
	rest := []byte(text)
	for {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}
		if b.Type != "CERTIFICATE" {
			return nil, errors.New("sso: not a certificate")
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			return nil, err
		}
		if !c.IsCA || (!now.IsZero() && (now.Before(c.NotBefore) || now.After(c.NotAfter))) {
			return nil, errors.New("sso: not a valid CA certificate")
		}
		certs = append(certs, c)
	}
	if len(certs) == 0 || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("sso: no PEM certificate")
	}
	return certs, nil
}

// hasInvisible reports whether s holds a character that reorders or hides
// text: a control (Unicode Cc), a format character such as the direction
// marks, embeddings and isolates or the zero-width space (Cf), or a line or
// paragraph separator (Zl, Zp). The zero-width non-joiner and joiner stay:
// some scripts need them (owner's decision, 2026-11-26).
func hasInvisible(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		if r == 0x200c || r == 0x200d {
			return false
		}
		return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
	})
}

func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}
