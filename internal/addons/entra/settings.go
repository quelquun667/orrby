package entra

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// Bounds of the settings.
const (
	DefaultIntervalMinutes = 60
	MinIntervalMinutes     = 15
	MaxIntervalMinutes     = 24 * 60
	// MaxSettingsGroups: the ids alone fit in the 64 KiB a settings save
	// reads (about 39 KiB for 1,000); the names come from Graph.
	MaxSettingsGroups = 1000
)

// The message keys of the settings errors (web/messages).
const (
	keyUnknown       = "addon_entra_settings_unknown"
	keyCloud         = "addon_entra_settings_cloud_invalid"
	keyTenant        = "addon_entra_settings_tenant_invalid"
	keyClient        = "addon_entra_settings_client_invalid"
	keyExpiry        = "addon_entra_settings_expiry_invalid"
	keyGroups        = "addon_entra_settings_groups_invalid"
	keyGroupsTooMany = "addon_entra_settings_groups_too_many"
	keyAdminGroup    = "addon_entra_settings_group_invalid"
	keyGuests        = "addon_entra_settings_guests_invalid"
	keyInterval      = "addon_entra_settings_interval_range"
)

// guidRE is a GUID in lower case. A tenant is never "common",
// "organizations", "consumers" nor a domain name: only its id.
var guidRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// isGUID reports whether s, once in lower case, is a GUID. Pure.
func isGUID(s string) bool { return guidRE.MatchString(strings.ToLower(s)) }

// Settings are the addon's settings, as stored by the core (EntraSettings
// in web/src/lib/api/types.ts). They hold no secret: the client secret is
// in the vault (addon.entra.client_secret), set through
// PUT /api/v1/addons/entra/secret.
type Settings struct {
	// Cloud is a key of CloudEndpoints ("global" by default).
	Cloud string `json:"cloud"`
	// TenantID and ClientID are GUIDs, in lower case; "" while not set.
	TenantID string `json:"tenantId"`
	ClientID string `json:"clientId"`
	// SecretExpiresOn is the date Entra ID shows next to the secret
	// ("YYYY-MM-DD"), "" for none.
	SecretExpiresOn string `json:"secretExpiresOn"`
	// Groups are the ids of the synced groups (0 to 1,000).
	Groups []string `json:"groups"`
	// AdminGroup is the id of the "Orrby administrators" group, "" for none.
	AdminGroup string `json:"adminGroup"`
	// IncludeGuests keeps the guests of the synced groups.
	IncludeGuests bool `json:"includeGuests"`
	// IntervalMinutes is the time between two syncs, 15 to 1,440.
	IntervalMinutes int `json:"intervalMinutes"`
}

// defaultSettings are the settings of an addon just added.
func defaultSettings() Settings {
	return Settings{Cloud: "global", Groups: []string{}, IntervalMinutes: DefaultIntervalMinutes}
}

// ParseSettings reads stored or sent settings: empty or {} gives the
// defaults. An unknown field, a value of the wrong type or out of its
// bounds is a *addon.FieldError, joined when there are several. GUIDs are
// kept in lower case. Pure.
func ParseSettings(raw json.RawMessage) (Settings, error) {
	s := defaultSettings()
	if len(bytes.TrimSpace(raw)) == 0 {
		return s, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return Settings{}, &addon.FieldError{Field: "settings", Key: keyUnknown}
	}
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	var errs []error
	bad := func(field, key string) { errs = append(errs, &addon.FieldError{Field: field, Key: key}) }
	for _, name := range names {
		v := fields[name]
		switch name {
		case "cloud":
			if json.Unmarshal(v, &s.Cloud) != nil {
				bad(name, keyCloud)
			}
		case "tenantId":
			if json.Unmarshal(v, &s.TenantID) != nil {
				bad(name, keyTenant)
			}
		case "clientId":
			if json.Unmarshal(v, &s.ClientID) != nil {
				bad(name, keyClient)
			}
		case "secretExpiresOn":
			if json.Unmarshal(v, &s.SecretExpiresOn) != nil {
				bad(name, keyExpiry)
			}
		case "groups":
			if json.Unmarshal(v, &s.Groups) != nil {
				bad(name, keyGroups)
			}
			if s.Groups == nil {
				s.Groups = []string{}
			}
		case "adminGroup":
			if json.Unmarshal(v, &s.AdminGroup) != nil {
				bad(name, keyAdminGroup)
			}
		case "includeGuests":
			if json.Unmarshal(v, &s.IncludeGuests) != nil {
				bad(name, keyGuests)
			}
		case "intervalMinutes":
			if json.Unmarshal(v, &s.IntervalMinutes) != nil {
				bad(name, keyInterval)
			}
		default:
			bad(name, keyUnknown)
		}
	}
	if len(errs) > 0 {
		return Settings{}, errors.Join(errs...)
	}
	if err := s.check(); err != nil {
		return Settings{}, err
	}
	return s, nil
}

// check validates s and puts its GUIDs in lower case.
func (s *Settings) check() error {
	var errs []error
	bad := func(field, key string) { errs = append(errs, &addon.FieldError{Field: field, Key: key}) }
	if _, ok := CloudEndpoints(s.Cloud); !ok {
		bad("cloud", keyCloud)
	}
	s.TenantID = strings.ToLower(s.TenantID)
	if s.TenantID != "" && !isGUID(s.TenantID) {
		bad("tenantId", keyTenant)
	}
	s.ClientID = strings.ToLower(s.ClientID)
	if s.ClientID != "" && !isGUID(s.ClientID) {
		bad("clientId", keyClient)
	}
	if s.SecretExpiresOn != "" {
		if _, err := time.Parse(dateLayout, s.SecretExpiresOn); err != nil {
			bad("secretExpiresOn", keyExpiry)
		}
	}
	if len(s.Groups) > MaxSettingsGroups {
		bad("groups", keyGroupsTooMany)
	} else {
		seen := make(map[string]bool, len(s.Groups))
		for i, g := range s.Groups {
			g = strings.ToLower(g)
			s.Groups[i] = g
			if !isGUID(g) || seen[g] {
				bad("groups", keyGroups)
				break
			}
			seen[g] = true
		}
	}
	s.AdminGroup = strings.ToLower(s.AdminGroup)
	if s.AdminGroup != "" && !isGUID(s.AdminGroup) {
		bad("adminGroup", keyAdminGroup)
	}
	if s.IntervalMinutes == 0 {
		s.IntervalMinutes = DefaultIntervalMinutes
	}
	if s.IntervalMinutes < MinIntervalMinutes || s.IntervalMinutes > MaxIntervalMinutes {
		bad("intervalMinutes", keyInterval)
	}
	return errors.Join(errs...)
}

// Configured reports whether a sync can be tried: a tenant, an
// application and at least one group.
func (s Settings) Configured() bool {
	return s.TenantID != "" && s.ClientID != "" && len(s.Groups) > 0
}

// Interval is the time between two syncs.
func (s Settings) Interval() time.Duration { return time.Duration(s.IntervalMinutes) * time.Minute }

// NormalizeSettings returns settings with every key present and the
// defaults applied (addon.SettingsNormalizer); unreadable settings come
// back unchanged. Pure.
func (a *Addon) NormalizeSettings(settings json.RawMessage) json.RawMessage {
	s, err := ParseSettings(settings)
	if err != nil {
		return settings
	}
	b, err := json.Marshal(s)
	if err != nil {
		return settings
	}
	return b
}
