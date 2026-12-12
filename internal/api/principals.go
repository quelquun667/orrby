package api

import (
	"context"
	"net/http"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/db/store"
)

// GET /principals?q= (#273, owner's decision 2026-11-25): at most 20 people
// (enabled accounts) and groups whose name contains q, groups first, for the
// Permissions window and the Administration pages. Only the id, the name and
// the kind: nothing else about anyone.

const (
	principalsMax  = 20
	principalsQMax = 64
)

type principalsResponse struct {
	Principals []principalJSON `json:"principals"`
}

// mayPickPrincipals is who may list people and groups: an administrator
// (by session: a token never reaches this route), a person with "Full
// control" through an entry somewhere, who needs to name people in a
// Permissions window, or a person who may use Calendar or Reminders, to
// share a calendar or a list (1.9.0, owner's decision on question 1,
// option A, 2026-12-12). Pure.
func mayPickPrincipals(isAdmin, hasFullEntry, mayShare bool) bool {
	return isAdmin || hasFullEntry || mayShare
}

// sharingAddons are the components whose objects a person shares (1.9.0):
// a person who may use one of them, running, may pick people.
var sharingAddons = []string{"calendar", "reminders"}

// mayShare reports whether u may share a calendar or a list: Calendar or
// Reminders added and running, and open to u (#78). An error is returned,
// never "allowed".
func (s *Server) mayShare(ctx context.Context, userID int64) (bool, error) {
	if s.addons == nil {
		return false, nil
	}
	for _, id := range sharingAddons {
		if _, state := s.addons.Route(id); state != AddonRunning {
			continue
		}
		ok, err := s.AddonAllowed(ctx, userID, id)
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

// pickPrincipals keeps at most max principals, groups first, each list
// already sorted by name. Pure.
func pickPrincipals(groups []store.SearchPrincipalGroupsRow, users []store.SearchPrincipalUsersRow, max int) []principalJSON {
	out := make([]principalJSON, 0, max)
	for _, g := range groups {
		if len(out) == max {
			return out
		}
		out = append(out, principalJSON{Kind: "group", ID: g.ID, Name: g.Name})
	}
	for _, u := range users {
		if len(out) == max {
			return out
		}
		out = append(out, principalJSON{Kind: "user", ID: u.ID, Name: u.Username})
	}
	return out
}

func (s *Server) listPrincipals(w http.ResponseWriter, r *http.Request) {
	if accessByToken(r) {
		s.writeTxError(w, r, errAccessToken)
		return
	}
	ctx := r.Context()
	u := currentSession(r).user
	hasFull, share := false, false
	if !u.IsAdmin {
		var err error
		if hasFull, err = s.q.HasFullEntry(ctx, u.ID); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	if !u.IsAdmin && !hasFull {
		var err error
		if share, err = s.mayShare(ctx, u.ID); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	if !mayPickPrincipals(u.IsAdmin, hasFull, share) {
		writeError(w, http.StatusForbidden, "forbidden", "You cannot pick people.")
		return
	}
	q := r.URL.Query().Get("q")
	if utf8.RuneCountInString(q) > principalsQMax {
		writeValidation(w, "The search is too long.", map[string]string{"q": "too_long"})
		return
	}
	groups, err := s.q.SearchPrincipalGroups(ctx, store.SearchPrincipalGroupsParams{Q: q, Max: principalsMax})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	users, err := s.q.SearchPrincipalUsers(ctx, store.SearchPrincipalUsersParams{Q: q, Max: principalsMax})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, principalsResponse{Principals: pickPrincipals(groups, users, principalsMax)})
}
