package api

import "context"

// meJSON is the answer of GET /auth/me (MeResponse in web/src/lib/api/types.ts):
// the user, and the addons added on this instance.
type meJSON struct {
	User   userJSON         `json:"user"`
	Addons []addedAddonJSON `json:"addons"`
	// CanCreateLinks is user.linkPermission.effective (v0.5, #245).
	CanCreateLinks bool `json:"canCreateLinks"`
	// CanExport: exports are on (the setting personalExport), so the
	// archive of GET /account/export and the exports of the addons answer.
	CanExport bool `json:"canExport"`
	// Confirm is how this session confirms before a sensitive action, and
	// until when its last confirmation holds (#329).
	Confirm confirmStateJSON `json:"confirm"`
	// Update tells an administrator a newer release is out (updates.go);
	// absent for everyone else, and when there is none.
	Update *meUpdateJSON `json:"update,omitempty"`
	// BaseURL is Orrby's address in effect, "" when none (#95): the pages
	// show it for the calendar sync and the network drive, and say when
	// they are open at another address.
	BaseURL string `json:"baseUrl"`
}

// addedAddonJSON is an added addon as GET /auth/me shows it (AddedAddon).
type addedAddonJSON struct {
	ID    string               `json:"id"`
	State string               `json:"state"`
	Menu  []addonMenuEntryJSON `json:"menu"`
}

// addonMenuEntryJSON is one sidebar entry of an added addon (AddonMenuEntry).
type addonMenuEntryJSON struct {
	ID       string `json:"id"`
	LabelKey string `json:"labelKey"`
	Path     string `json:"path"`
	Icon     string `json:"icon"`
}

// addedAddons lists the addons added on this instance, for GET /auth/me:
// running ("added") or in error, in the order of the registry, each with
// the sidebar entries of its manifest. Always lists, never null, so the web
// app can range over them. An addon closed to the signed-in account is
// left out, in error or not (#78): the rules are read once (addonGate). A
// request without an account lists none.
func (s *Server) addedAddons(ctx context.Context) ([]addedAddonJSON, error) {
	out := []addedAddonJSON{}
	if s.addons == nil {
		return out, nil
	}
	u, ok := RequestUser(ctx)
	if !ok {
		return out, nil
	}
	gate, err := s.addonGateFor(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	for _, a := range s.addons.Added() {
		if ok, err := gate.allowed(ctx, a.ID); err != nil {
			return nil, err
		} else if !ok {
			continue
		}
		state := "added"
		if a.InError {
			state = "error"
		}
		menu := make([]addonMenuEntryJSON, 0, len(a.Menu))
		for _, e := range a.Menu {
			menu = append(menu, addonMenuEntryJSON(e))
		}
		out = append(out, addedAddonJSON{ID: a.ID, State: state, Menu: menu})
	}
	return out, nil
}
