package ldap

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	goldap "github.com/go-ldap/ldap/v3"

	"github.com/quelquun667/orrby/internal/addon"
)

// The kinds of directory: Active Directory (or Samba AD), or another LDAP
// server (OpenLDAP, 389 Directory Server, ...).
const (
	KindAD   = "ad"
	KindLDAP = "ldap"
)

// Bounds of the settings.
const (
	DefaultIntervalMinutes = 60
	MinIntervalMinutes     = 15
	MaxIntervalMinutes     = 24 * 60
	MaxServers             = 3
	MaxGroups              = 100
	maxDNBytes             = 1024
	maxFilterBytes         = 4096
	maxCABytes             = 64 << 10
)

// The message keys of the settings errors (web/messages, LdapSettingsProblem
// in web/src/lib/api/types.ts).
const (
	keyUnknown       = "addon_ldap_settings_unknown"
	keyRequired      = "addon_ldap_settings_required"
	keyServersCount  = "addon_ldap_settings_servers_count"
	keyServerScheme  = "addon_ldap_settings_server_scheme"
	keyServerInvalid = "addon_ldap_settings_server_invalid"
	keyCAInvalid     = "addon_ldap_settings_ca_invalid"
	keyDNInvalid     = "addon_ldap_settings_dn_invalid"
	keyFilterInvalid = "addon_ldap_settings_filter_invalid"
	keyAttrInvalid   = "addon_ldap_settings_attr_invalid"
	keyIDAttr        = "addon_ldap_settings_id_attr"
	keyKind          = "addon_ldap_settings_kind"
	keyGroupsCount   = "addon_ldap_settings_groups_count"
	keyIntervalRange = "addon_ldap_settings_interval_range"
)

// Settings are the component's settings, as stored by the core (LdapSettings
// in web/src/lib/api/types.ts). They hold no secret: the service account's
// password is in the vault (addon.ldap.bind_password), set through
// PUT /api/v1/addons/ldap/password.
type Settings struct {
	// Kind is "ad" (Active Directory, Samba AD) or "ldap".
	Kind string `json:"kind"`
	// Servers are 1 to 3 addresses, tried in order: ldaps://host[:port],
	// or ldap://host[:port], always upgraded by StartTLS. Plain LDAP is
	// refused, with no setting to allow it.
	Servers []string `json:"servers"`
	// CACert is an optional PEM CA certificate trusted on top of the
	// system's roots (a domain controller signed by AD CS needs it).
	CACert string `json:"caCert"`
	// BindDN is the service account's DN; its password is in the vault.
	BindDN string `json:"bindDn"`
	// UserBase is where the people are searched (subtree).
	UserBase string `json:"userBase"`
	// UserFilter narrows the people ("(objectClass=user)" by default).
	UserFilter string `json:"userFilter"`
	// UsernameAttr, DisplayNameAttr and EmailAttr name the attributes.
	UsernameAttr    string `json:"usernameAttr"`
	DisplayNameAttr string `json:"displayNameAttr"`
	EmailAttr       string `json:"emailAttr"`
	// IDAttr is the stable id: "objectGUID" (AD) or "entryUUID".
	IDAttr string `json:"idAttr"`
	// DisabledAttr, for an LDAP server only, marks a disabled account when
	// present and not "false" or "0" (nsAccountLock, pwdAccountLockedTime);
	// empty: none. AD uses userAccountControl and accountExpires.
	DisabledAttr string `json:"disabledAttr"`
	// Groups are the DNs of the synced groups: their members, nested
	// groups included, are Orrby's directory accounts.
	Groups []string `json:"groups"`
	// AdminGroup is the DN of the "Orrby administrators" group, empty for
	// none. Its members are synced too.
	AdminGroup string `json:"adminGroup"`
	// IntervalMinutes is the time between two syncs, 15 to 1,440.
	IntervalMinutes int `json:"intervalMinutes"`
}

// defaults fills the fields left empty, by kind.
func (s *Settings) defaults() {
	if s.Kind == "" {
		s.Kind = KindAD
	}
	ad := s.Kind == KindAD
	pick := func(f *string, adValue, ldapValue string) {
		if *f == "" {
			if ad {
				*f = adValue
			} else {
				*f = ldapValue
			}
		}
	}
	pick(&s.UserFilter, "(&(objectCategory=person)(objectClass=user))", "(objectClass=inetOrgPerson)")
	pick(&s.UsernameAttr, "sAMAccountName", "uid")
	pick(&s.DisplayNameAttr, "displayName", "displayName")
	pick(&s.EmailAttr, "mail", "mail")
	pick(&s.IDAttr, "objectGUID", "entryUUID")
	if s.IntervalMinutes == 0 {
		s.IntervalMinutes = DefaultIntervalMinutes
	}
}

// Interval is the time between two syncs.
func (s Settings) Interval() time.Duration { return time.Duration(s.IntervalMinutes) * time.Minute }

// attrName is an LDAP attribute description: a name or an OID.
var attrName = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9-]{0,63}|[0-9]+(?:\.[0-9]+){1,30})$`)

// ParseSettings reads stored or sent settings: empty or {} gives the
// defaults (with no server, which Configured reports). An unknown field, a
// value of the wrong type or out of its bounds is a *addon.FieldError,
// joined when there are several. Pure.
func ParseSettings(raw json.RawMessage) (Settings, error) {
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
	str := func(name string, v json.RawMessage, dst *string, limit int) bool {
		if json.Unmarshal(v, dst) != nil || len(*dst) > limit || !utf8.ValidString(*dst) || hasControl(*dst) {
			bad(name, keyUnknown)
			return false
		}
		*dst = strings.TrimSpace(*dst)
		return true
	}
	for name, v := range fields {
		switch name {
		case "kind":
			if str(name, v, &s.Kind, 8) && s.Kind != KindAD && s.Kind != KindLDAP {
				bad(name, keyKind)
			}
		case "servers":
			if json.Unmarshal(v, &s.Servers) != nil {
				bad(name, keyServerInvalid)
			}
		case "caCert":
			if json.Unmarshal(v, &s.CACert) != nil || len(s.CACert) > maxCABytes {
				bad(name, keyCAInvalid)
			}
		case "bindDn":
			str(name, v, &s.BindDN, maxDNBytes)
		case "userBase":
			str(name, v, &s.UserBase, maxDNBytes)
		case "userFilter":
			str(name, v, &s.UserFilter, maxFilterBytes)
		case "usernameAttr":
			str(name, v, &s.UsernameAttr, 64)
		case "displayNameAttr":
			str(name, v, &s.DisplayNameAttr, 64)
		case "emailAttr":
			str(name, v, &s.EmailAttr, 64)
		case "idAttr":
			str(name, v, &s.IDAttr, 64)
		case "disabledAttr":
			str(name, v, &s.DisabledAttr, 64)
		case "groups":
			if json.Unmarshal(v, &s.Groups) != nil {
				bad(name, keyDNInvalid)
			}
		case "adminGroup":
			str(name, v, &s.AdminGroup, maxDNBytes)
		case "intervalMinutes":
			if json.Unmarshal(v, &s.IntervalMinutes) != nil ||
				s.IntervalMinutes < MinIntervalMinutes || s.IntervalMinutes > MaxIntervalMinutes {
				bad(name, keyIntervalRange)
			}
		default:
			bad(name, keyUnknown)
		}
	}
	if len(errs) > 0 {
		return Settings{}, errors.Join(errs...)
	}
	s.defaults()
	if err := s.check(); err != nil {
		return Settings{}, err
	}
	return s, nil
}

// check applies the rules that need every field. A server-less settings
// (just added, not filled yet) passes: the addon then does nothing.
func (s *Settings) check() error {
	var errs []error
	bad := func(field, key string) { errs = append(errs, &addon.FieldError{Field: field, Key: key}) }
	if len(s.Servers) > MaxServers {
		bad("servers", keyServersCount)
	}
	for i, raw := range s.Servers {
		u, key := ParseServer(raw)
		if key != "" {
			bad("servers", key)
			continue
		}
		s.Servers[i] = u.String()
	}
	if s.CACert != "" {
		if _, err := ParseCA(s.CACert); err != nil {
			bad("caCert", keyCAInvalid)
		}
	}
	configured := len(s.Servers) > 0
	dn := func(field, v string, required bool) {
		switch {
		case v == "" && required:
			bad(field, keyRequired)
		case v != "" && !validDN(v):
			bad(field, keyDNInvalid)
		}
	}
	dn("bindDn", s.BindDN, configured)
	dn("userBase", s.UserBase, configured)
	dn("adminGroup", s.AdminGroup, false)
	if len(s.Groups) > MaxGroups {
		bad("groups", keyGroupsCount)
	}
	for _, g := range s.Groups {
		if len(g) > maxDNBytes || !validDN(g) {
			bad("groups", keyDNInvalid)
			break
		}
	}
	if _, err := goldap.CompileFilter(s.UserFilter); err != nil || !strings.HasPrefix(s.UserFilter, "(") {
		bad("userFilter", keyFilterInvalid)
	}
	for field, v := range map[string]string{
		"usernameAttr": s.UsernameAttr, "displayNameAttr": s.DisplayNameAttr, "emailAttr": s.EmailAttr,
	} {
		if !attrName.MatchString(v) {
			bad(field, keyAttrInvalid)
		}
	}
	if s.DisabledAttr != "" && !attrName.MatchString(s.DisabledAttr) {
		bad("disabledAttr", keyAttrInvalid)
	}
	if s.IDAttr != "objectGUID" && s.IDAttr != "entryUUID" {
		bad("idAttr", keyIDAttr)
	}
	return errors.Join(errs...)
}

// Configured reports whether the settings name a directory to reach.
func (s Settings) Configured() bool { return len(s.Servers) > 0 }

// ParseServer reads one address: ldaps:// or ldap:// (StartTLS), a host,
// an optional port, nothing else. The key names the problem, "" when it is
// fine. Pure.
func ParseServer(raw string) (*url.URL, string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return nil, keyServerInvalid
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "ldaps" && scheme != "ldap" {
		return nil, keyServerScheme
	}
	if u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, keyServerInvalid
	}
	host, port := u.Hostname(), u.Port()
	if host == "" || strings.ContainsAny(host, " %") {
		return nil, keyServerInvalid
	}
	if port != "" {
		if p, ok := portNumber(port); !ok || p == 0 {
			return nil, keyServerInvalid
		}
	}
	out := &url.URL{Scheme: scheme, Host: strings.ToLower(u.Host)}
	if port == "" {
		out.Host = strings.ToLower(net.JoinHostPort(host, map[string]string{"ldaps": "636", "ldap": "389"}[scheme]))
	}
	return out, ""
}

func portNumber(s string) (int, bool) {
	if len(s) > 5 {
		return 0, false
	}
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, n <= 65535
}

// ParseCA reads the PEM CA certificates of the setting: at least one, all
// CA certificates. Expiry is checked by Test, not here (Validate does not
// depend on the clock).
func ParseCA(text string) ([]*x509.Certificate, error) {
	var out []*x509.Certificate
	rest := []byte(text)
	for {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}
		if b.Type != "CERTIFICATE" {
			return nil, errors.New("ldap: not a certificate")
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			return nil, err
		}
		if !c.IsCA {
			return nil, errors.New("ldap: not a CA certificate")
		}
		out = append(out, c)
	}
	if len(out) == 0 || len(bytes.TrimSpace(rest)) > 0 {
		return nil, errors.New("ldap: no PEM certificate")
	}
	return out, nil
}

func validDN(s string) bool {
	if hasControl(s) {
		return false
	}
	d, err := goldap.ParseDN(s)
	return err == nil && len(d.RDNs) > 0
}

// hasControl reports a control character (NUL included).
func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}
