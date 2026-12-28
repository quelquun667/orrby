package api

// Instance settings an admin changes in Administration > Storage (and the
// check for a new version, in Administration > About; Orrby's address, in
// Administration > Security, read here and changed by PUT /admin/base-url)
// (AdminSettings in web/src/lib/api/types.ts): GET and PATCH
// /admin/settings, kept in the settings table.

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"sync"

	"github.com/quelquun667/orrby/internal/addon/ical"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/serverzone"
)

// settingHomeDiskForQuotaUsers is the key of homeDiskForQuotaUsers:
// "true" or "false", missing (or anything else) is off.
const settingHomeDiskForQuotaUsers = "home_disk_for_quota_users"

// settingLinkCreation is the key of linkCreation, the server's default of the
// permission "Create links" (v0.5, #245): "everyone" or "allowed_only". The
// setup's audience fixes it (personal: everyone, team: allowed_only) while
// the key is never written, so an installation that moves to 0.5 keeps
// "everyone" when its audience is personal. The links' server issue reads it
// through linkCreationDefault.
const settingLinkCreation = "link_creation_default"

const (
	linkCreationEveryone    = "everyone"
	linkCreationAllowedOnly = "allowed_only"
)

type adminSettingsJSON struct {
	HomeDiskForQuotaUsers bool   `json:"homeDiskForQuotaUsers"`
	LinkCreation          string `json:"linkCreation"`
	// UpdateCheck is the check for a new version (updates.go), on by
	// default.
	UpdateCheck bool `json:"updateCheck"`
	// PersonalExport: each person may export their own data, the archive
	// of GET /account/export and the exports of the addons (account_export.go).
	PersonalExport bool `json:"personalExport"`
	// Orrby's address (#95, base_url.go): read here, changed by PUT
	// /admin/base-url only; PATCH refuses it as an unknown field.
	baseURLJSON
	// The server's time zone (#168, serverZoneSetting): PATCH changes
	// TimeZone only; the machine's zone and the names accepted are
	// read-only, refused by PATCH as unknown fields.
	TimeZone string `json:"timeZone"`
	// TimeZoneChosen: an administrator has chosen the zone in Orrby (a PATCH
	// of timeZone that succeeded, the value kept or changed); read-only.
	TimeZoneChosen  bool               `json:"timeZoneChosen"`
	TimeZoneMachine serverzone.Machine `json:"timeZoneMachine"`
	TimeZones       []string           `json:"timeZones"`
}

// serverZoneMu orders the changes of the server's zone, so that the value
// written and the zone put in effect (serverzone.Set) are the same one.
var serverZoneMu sync.Mutex

// serverZoneSetting is the server's zone setting in effect: the stored
// value when this version accepts it, else serverzone.FollowMachine (a key
// missing, or a name a later version removed: the start ran it as the
// machine's zone, ApplyServerZone).
func (s *Server) serverZoneSetting(ctx context.Context) (string, error) {
	v, ok, err := storedSetting(ctx, s.q, serverzone.SettingKey)
	if err != nil || !ok || (v != serverzone.FollowMachine && !serverzone.Accepted(v)) {
		return serverzone.FollowMachine, err
	}
	return v, nil
}

// saveServerZone writes the server's zone value (one Resolve accepts), with
// its audit entry, puts it in effect at once and logs the change; nothing
// of that when it is the value stored already. In every case that succeeds, it
// notes that an administrator has chosen (serverzone.ChosenKey, with its own
// audit entry the first time), kept value included.
func (s *Server) saveServerZone(r *http.Request, value string) error {
	loc, err := serverzone.Resolve(value, serverzone.ThisMachine(s.now()))
	if err != nil {
		return err
	}
	serverZoneMu.Lock()
	defer serverZoneMu.Unlock()
	// "Same value" is the one stored, not the one in effect: a stored name
	// this version refuses runs as the machine's zone, and a PATCH of
	// "machine" then rewrites the key.
	if stored, ok, err := storedSetting(r.Context(), s.q, serverzone.SettingKey); err != nil {
		return err
	} else if ok && stored == value {
		return s.noteZoneChosen(r)
	}
	from, err := s.serverZoneSetting(r.Context())
	if err != nil {
		return err
	}
	if err := s.setSettingAudited(r, serverzone.SettingKey, value); err != nil { // #277
		return err
	}
	serverzone.Set(loc)
	s.logger.Info("server time zone changed", "from", from, "to", value)
	return s.noteZoneChosen(r)
}

// noteZoneChosen writes serverzone.ChosenKey; audited once (an unchanged
// setting writes no second entry).
func (s *Server) noteZoneChosen(r *http.Request) error {
	return s.setSettingAudited(r, serverzone.ChosenKey, "1")
}

// serverZoneChosen reports serverzone.ChosenKey.
func (s *Server) serverZoneChosen(ctx context.Context) (bool, error) {
	v, ok, err := storedSetting(ctx, s.q, serverzone.ChosenKey)
	return ok && v == "1", err
}

// linkCreationDefault is the server's default of the permission "Create
// links": the stored value, else the one the setup's audience gives.
func (s *Server) linkCreationDefault(ctx context.Context) (string, error) {
	v, err := linkCreationDefaultOf(ctx, s.q)
	return string(v), err
}

// homeDiskForQuotaUsers reports whether accounts with a quota see the
// server's disk on the home page.
func (s *Server) homeDiskForQuotaUsers(ctx context.Context) (bool, error) {
	v, err := s.setting(ctx, settingHomeDiskForQuotaUsers, "false")
	return v == "true", err
}

func (s *Server) adminSettingsOf(ctx context.Context) (adminSettingsJSON, error) {
	on, err := s.homeDiskForQuotaUsers(ctx)
	if err != nil {
		return adminSettingsJSON{}, err
	}
	link, err := s.linkCreationDefault(ctx)
	if err != nil {
		return adminSettingsJSON{}, err
	}
	check, err := s.updateCheckOn(ctx)
	if err != nil {
		return adminSettingsJSON{}, err
	}
	export, err := s.personalExportOn(ctx)
	if err != nil {
		return adminSettingsJSON{}, err
	}
	zone, err := s.serverZoneSetting(ctx)
	if err != nil {
		return adminSettingsJSON{}, err
	}
	chosen, err := s.serverZoneChosen(ctx)
	return adminSettingsJSON{HomeDiskForQuotaUsers: on, LinkCreation: link, UpdateCheck: check,
		PersonalExport: export, baseURLJSON: s.baseURLState(),
		TimeZone: zone, TimeZoneChosen: chosen, TimeZoneMachine: serverzone.ThisMachine(s.now()), TimeZones: ical.ZoneNames()}, err
}

func (s *Server) getAdminSettings(w http.ResponseWriter, r *http.Request) {
	resp, err := s.adminSettingsOf(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// patchAdminSettings applies a partial AdminSettings: absent fields keep
// their value; an unknown field, or one of the wrong type (null included),
// is a 422 naming it, and nothing is changed.
func (s *Server) patchAdminSettings(w http.ResponseWriter, r *http.Request) {
	var raw map[string]json.RawMessage
	if !decodeJSON(w, r, &raw) {
		return
	}
	if raw == nil { // the body was null
		writeError(w, http.StatusBadRequest, "bad_request", "The request body is not valid JSON for this endpoint.")
		return
	}
	fields := map[string]string{}
	var homeDisk *bool
	var linkCreation *string
	var updateCheck, personalExport *bool
	var timeZone *string
	for name, v := range raw {
		switch name {
		case "updateCheck":
			var b bool
			if bytes.Equal(bytes.TrimSpace(v), []byte("null")) || json.Unmarshal(v, &b) != nil {
				fields[name] = auth.FieldInvalid
				continue
			}
			updateCheck = &b
		case "homeDiskForQuotaUsers":
			var b bool
			if bytes.Equal(bytes.TrimSpace(v), []byte("null")) || json.Unmarshal(v, &b) != nil {
				fields[name] = auth.FieldInvalid
				continue
			}
			homeDisk = &b
		case "linkCreation":
			var str string
			if json.Unmarshal(v, &str) != nil || (str != linkCreationEveryone && str != linkCreationAllowedOnly) {
				fields[name] = auth.FieldInvalid
				continue
			}
			linkCreation = &str
		case "personalExport":
			var b bool
			if bytes.Equal(bytes.TrimSpace(v), []byte("null")) || json.Unmarshal(v, &b) != nil {
				fields[name] = auth.FieldInvalid
				continue
			}
			personalExport = &b
		case "timeZone":
			// "machine" or a name of timeZones; "", "Local", a path, null
			// or not a string is invalid.
			var str string
			if json.Unmarshal(v, &str) != nil || (str != serverzone.FollowMachine && !serverzone.Accepted(str)) {
				fields[name] = auth.FieldInvalid
				continue
			}
			timeZone = &str
		default:
			fields[name] = auth.FieldInvalid
		}
	}
	if len(fields) > 0 {
		writeValidation(w, "Some settings are not valid.", fields)
		return
	}
	if homeDisk != nil {
		v := "false"
		if *homeDisk {
			v = "true"
		}
		// GET /home puts the setting in its memo's key: no stale answer.
		err := s.setSettingAudited(r, settingHomeDiskForQuotaUsers, v) // #277
		if err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	if linkCreation != nil {
		err := s.setSettingAudited(r, settingLinkCreation, *linkCreation) // #277
		if err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	if updateCheck != nil {
		if err := s.saveUpdateCheck(r, *updateCheck); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	if personalExport != nil {
		if err := s.setSettingAudited(r, settingPersonalExport, strconv.FormatBool(*personalExport)); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	if timeZone != nil {
		if err := s.saveServerZone(r, *timeZone); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	resp, err := s.adminSettingsOf(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
