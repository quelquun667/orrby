package entra

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
)

// GroupHit is one group found by a search (EntraGroupHit in types.ts).
type GroupHit struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// maxQuery bounds a search, in characters; maxHits the groups it returns.
const (
	maxQuery = 64
	maxHits  = 25
)

// validQuery: 1 to 64 characters, no control character. Pure.
func validQuery(q string) bool {
	n := utf8.RuneCountInString(q)
	if n == 0 || n > maxQuery || !utf8.ValidString(q) || strings.TrimSpace(q) == "" {
		return false
	}
	for _, c := range q {
		if unicode.IsControl(c) {
			return false
		}
	}
	return true
}

// searchTerm is q inside "displayName:…" of $search: '"' and '\' escaped
// by '\'. Pure.
func searchTerm(q string) string {
	return `"displayName:` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(q) + `"`
}

// kindOf names a group for the screen: microsoft365 for a Unified group,
// security for a security group, other otherwise. Pure.
func kindOf(g GraphGroupInfo) string {
	switch {
	case g.unified():
		return "microsoft365"
	case g.SecurityEnabled != nil && *g.SecurityEnabled:
		return "security"
	}
	return "other"
}

func (a *Addon) getGroups(w http.ResponseWriter, r *http.Request, h addon.Host) {
	q := r.URL.Query().Get("q")
	if !validQuery(q) {
		writeError(w, http.StatusUnprocessableEntity, "addon_entra_search_invalid", "invalid search")
		return
	}
	_, s, err := a.running()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the Entra ID addon is stopped")
		return
	}
	if s.TenantID == "" || s.ClientID == "" {
		writeError(w, http.StatusConflict, keyNotConfigured, "save the tenant and the application first")
		return
	}
	secret, err := readSecret(r.Context(), h, s, true)
	if err != nil {
		writeError(w, http.StatusConflict, keyNotConfigured, "save the client secret first")
		return
	}
	if !a.allow(&a.searches, searchesPerMinute, h.Now()) {
		writeError(w, http.StatusTooManyRequests, "addon_entra_search_busy", "too many searches, try again in a minute")
		return
	}
	hits, err := a.searchGroups(r.Context(), h, s, secret, q)
	if err != nil {
		writeError(w, http.StatusBadGateway, keyOf(err), "Graph could not be searched")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": hits})
}

// searchGroups finds at most 25 groups by name, or the one whose id is q.
// The query is built by url.Values, never by concatenation: what the
// administrator types stays one value of $search.
func (a *Addon) searchGroups(ctx context.Context, h addon.Host, s Settings, secret, q string) ([]GroupHit, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	r, err := a.session(h, s, secret, true)
	if err != nil {
		return nil, err
	}
	hits := []GroupHit{}
	if isGUID(q) {
		info, found, err := r.groupInfo(ctx, strings.ToLower(q))
		if err != nil || !found {
			return hits, err
		}
		return append(hits, GroupHit{ID: strings.ToLower(info.ID), Name: info.DisplayName, Kind: kindOf(info)}), nil
	}
	ans, err := r.get(ctx, r.graphURL("groups", url.Values{
		"$search": {searchTerm(q)}, "$select": {selectSearch}, "$top": {"25"}, "$count": {"true"}}), true)
	if err != nil {
		return nil, err
	}
	if err := statusProblem(ans.status); err != nil {
		return nil, err
	}
	var page struct {
		Value []GraphGroupInfo `json:"value"`
	}
	if json.Unmarshal(ans.body, &page) != nil {
		return nil, fail(keyBadAnswer)
	}
	for _, g := range page.Value {
		if len(hits) == maxHits {
			break
		}
		if !isGUID(g.ID) {
			return nil, fail(keyBadAnswer)
		}
		hits = append(hits, GroupHit{ID: strings.ToLower(g.ID), Name: g.DisplayName, Kind: kindOf(g)})
	}
	return hits, nil
}
