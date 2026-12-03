package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
)

// The settings of a configurable addon (addon.Configurable), shown and
// saved in Administration > Components: GET and PUT
// /admin/addons/{id}/settings (AddonSettingsResponse in types.ts).

// Errors of the settings routes, wrapped by AddonSettingsAdmin.
var (
	// ErrAddonNotConfigurable: the addon takes no settings (409
	// addon_not_configurable).
	ErrAddonNotConfigurable = errors.New("addons: this addon takes no settings")
	// ErrAddonNotAdded: the addon has no row to keep its settings in:
	// never added, or erased (409 addon_not_added).
	ErrAddonNotAdded = errors.New("addons: the addon is not added")
)

// AddonFieldError is a settings field refused by the addon's Validate: Key
// is a message key of the web app.
type AddonFieldError struct {
	Field, Key string
}

// AddonSettingsInvalid is the error of a refused save (422 validation with
// the fields).
type AddonSettingsInvalid struct {
	Fields []AddonFieldError
}

func (e *AddonSettingsInvalid) Error() string {
	return fmt.Sprintf("addons: %d settings refused", len(e.Fields))
}

// AddonSettingsAdmin reads and saves the settings of a configurable addon
// (*addonhost.Registry). Settings and SaveSettings answer ErrAddonNotFound,
// ErrAddonNotConfigurable or ErrAddonNotAdded; SaveSettings also
// *AddonSettingsInvalid, and keeps nothing then.
type AddonSettingsAdmin interface {
	// AddonSettings returns the stored settings, a JSON object.
	AddonSettings(ctx context.Context, id string) (json.RawMessage, error)
	// SaveAddonSettings validates the settings, hands them to the running
	// addon (Configurable.Apply), then stores them, logged with actor; it
	// returns them as stored.
	SaveAddonSettings(ctx context.Context, actor, id string, settings json.RawMessage) (json.RawMessage, error)
}

// AddonSettingsNormalizer is optionally implemented by an
// AddonSettingsAdmin (*addonhost.Registry): it gives the settings of a
// component as the component reads them, defaults applied (see
// addon.SettingsNormalizer), or unchanged when it has no reading of its
// own. The journal of a save compares those, not the stored text.
type AddonSettingsNormalizer interface {
	NormalizeAddonSettings(id string, settings json.RawMessage) json.RawMessage
}

type addonSettingsJSON struct {
	ID       string          `json:"id"`
	Settings json.RawMessage `json:"settings"`
}

func (s *Server) addonSettingsAdmin() AddonSettingsAdmin {
	a, _ := s.addons.(AddonSettingsAdmin)
	return a
}

// addonSettingsError answers an error of AddonSettingsAdmin.
func (s *Server) addonSettingsError(w http.ResponseWriter, r *http.Request, err error) {
	var invalid *AddonSettingsInvalid
	switch {
	case errors.Is(err, ErrAddonNotFound):
		WriteAddonNotFound(w)
	case errors.Is(err, ErrAddonNotConfigurable):
		writeError(w, http.StatusConflict, "addon_not_configurable", "This component takes no settings.")
	case errors.Is(err, ErrAddonNotAdded):
		writeError(w, http.StatusConflict, "addon_not_added", "Add the component before changing its settings.")
	case errors.As(err, &invalid):
		fields := make(map[string]string, len(invalid.Fields))
		for _, f := range invalid.Fields {
			fields[f.Field] = f.Key
		}
		writeValidation(w, "Some settings are not valid.", fields)
	default:
		s.internalError(w, r, err)
	}
}

// addonSettings: GET /admin/addons/{id}/settings.
func (s *Server) addonSettings(w http.ResponseWriter, r *http.Request) {
	admin := s.addonSettingsAdmin()
	if admin == nil {
		WriteAddonNotFound(w)
		return
	}
	id := chi.URLParam(r, "id")
	raw, err := admin.AddonSettings(r.Context(), id)
	if err != nil {
		s.addonSettingsError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, addonSettingsJSON{ID: id, Settings: raw})
}

// saveAddonSettings: PUT /admin/addons/{id}/settings, the body a JSON
// object (the whole settings, not a patch).
func (s *Server) saveAddonSettings(w http.ResponseWriter, r *http.Request) {
	admin := s.addonSettingsAdmin()
	if admin == nil {
		WriteAddonNotFound(w)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	var obj map[string]json.RawMessage
	if err != nil || json.Unmarshal(body, &obj) != nil || obj == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "The request body is not a JSON object.")
		return
	}
	u := currentSession(r).user
	id := chi.URLParam(r, "id")
	before, _ := admin.AddonSettings(r.Context(), id) // none yet: every field is a change
	raw, err := admin.SaveAddonSettings(r.Context(), fmt.Sprintf("user %s (%d)", u.Username, u.ID), id, body)
	if err != nil {
		s.addonSettingsError(w, r, err)
		return
	}
	// The journal compares the settings as the component reads them, so that
	// a field absent before and now at its default value is no change.
	wasRead, nowRead := before, raw
	if n, ok := admin.(AddonSettingsNormalizer); ok {
		wasRead, nowRead = n.NormalizeAddonSettings(id, before), n.NormalizeAddonSettings(id, raw)
	}
	s.auditAloneAll(r, addonSettingsEvents(id, obj, wasRead, nowRead)) // #277
	writeJSON(w, http.StatusOK, addonSettingsJSON{ID: id, Settings: raw})
}
