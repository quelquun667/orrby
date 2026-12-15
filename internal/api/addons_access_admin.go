package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/addonaccess"
	"github.com/quelquun667/orrby/internal/db/store"
)

// Administration > Components, "Who can use it" (#78): the rule of each
// component that serves people, read, changed and previewed, and the
// components a person may use. Admins only, never with a token (/admin is
// in tokenRefusedPrefixes), and no recent confirmation, as PUT
// /nodes/{id}/access. The decisions are addonaccess's; this file reads the
// requests, the rows and the names, and shapes the answers of
// web/src/lib/api/types.ts (AddonAccessResponse, AddonAccessPreview,
// UserAddonsResponse).

// addonForServerMessage is the message of 400 addon_for_server.
const addonForServerMessage = "This component serves the server: it has no list of who can use it."

// addonAccessInvalidMessage is the message of 422 validation of a rule.
const addonAccessInvalidMessage = "This list of who can use the component is not valid."

// The audiences of AdminAddon (AddonAudience).
const (
	audiencePeople = "people"
	audienceServer = "server"
)

// addonAccessPersonJSON is AddonAccessPerson.
type addonAccessPersonJSON struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Disabled bool   `json:"disabled"`
}

// addonAccessGroupJSON is AddonAccessGroup.
type addonAccessGroupJSON struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source"`
	// DirectoryKind is a directory group's kind of directory.
	DirectoryKind string `json:"directoryKind,omitempty"`
	// DirectoryMissingSince: a directory group absent at the last sync,
	// kept in the rule, without effect while empty.
	DirectoryMissingSince string `json:"directoryMissingSince,omitempty"`
}

// addonAccessJSON is AddonAccess.
type addonAccessJSON struct {
	Everyone bool                    `json:"everyone"`
	Users    []addonAccessPersonJSON `json:"users"`
	Groups   []addonAccessGroupJSON  `json:"groups"`
	// People counts the enabled accounts let in, each once.
	People int64 `json:"people"`
}

// addonAccessResponseJSON is AddonAccessResponse.
type addonAccessResponseJSON struct {
	ID     string          `json:"id"`
	Access addonAccessJSON `json:"access"`
}

// addonAccessRequestJSON is AddonAccessRequest. Everyone is a pointer: a
// body without it is refused rather than read as "nobody".
type addonAccessRequestJSON struct {
	Everyone *bool   `json:"everyone"`
	Users    []int64 `json:"users"`
	Groups   []int64 `json:"groups"`
}

// addonAccessPreviewJSON is AddonAccessPreview.
type addonAccessPreviewJSON struct {
	People      int64 `json:"people"`
	IncludesYou bool  `json:"includesYou"`
}

// userAddonJSON is one component of UserAddonsResponse.
type userAddonJSON struct {
	ID      string `json:"id"`
	Allowed bool   `json:"allowed"`
}

// userAddonsJSON is UserAddonsResponse.
type userAddonsJSON struct {
	Addons []userAddonJSON `json:"addons"`
}

// accessDirectory is every account and group, read once for a request:
// the names of a rule, whether an id exists, and the enabled accounts.
type accessDirectory struct {
	users   map[int64]store.User
	groups  map[int64]store.ListGroupsRow
	enabled int64
}

func loadAccessDirectory(ctx context.Context, q *store.Queries) (accessDirectory, error) {
	d := accessDirectory{users: map[int64]store.User{}, groups: map[int64]store.ListGroupsRow{}}
	users, err := q.ListUsers(ctx)
	if err != nil {
		return d, fmt.Errorf("list users: %w", err)
	}
	for _, u := range users {
		d.users[u.ID] = u
		if !u.Disabled {
			d.enabled++
		}
	}
	groups, err := q.ListGroups(ctx)
	if err != nil {
		return d, fmt.Errorf("list groups: %w", err)
	}
	for _, g := range groups {
		d.groups[g.ID] = g
	}
	return d, nil
}

// loadAccessDirectoryOf is loadAccessDirectory for PUT (#78, "Cost"): only
// the accounts of users and the groups of groups (the ids of the rule before
// and after, 400 at most), and the enabled accounts counted only when
// withEnabled. PUT reads it under the write lock, where every account of a
// large directory would hold the lock for nothing.
func loadAccessDirectoryOf(ctx context.Context, q *store.Queries, users, groups []int64, withEnabled bool) (accessDirectory, error) {
	d := accessDirectory{users: map[int64]store.User{}, groups: map[int64]store.ListGroupsRow{}}
	if len(users) > 0 {
		rows, err := q.ListAddonAccessUsers(ctx, users)
		if err != nil {
			return d, fmt.Errorf("accounts of a rule: %w", err)
		}
		for _, u := range rows {
			d.users[u.ID] = store.User{ID: u.ID, Username: u.Username, Disabled: u.Disabled}
		}
	}
	if len(groups) > 0 {
		rows, err := q.ListAddonAccessGroups(ctx, groups)
		if err != nil {
			return d, fmt.Errorf("groups of a rule: %w", err)
		}
		for _, g := range rows {
			d.groups[g.ID] = store.ListGroupsRow{ID: g.ID, Name: g.Name, Source: g.Source,
				DirectoryMissingSince: g.DirectoryMissingSince, DirectoryKind: g.DirectoryKind}
		}
	}
	if withEnabled {
		n, err := q.CountEnabledUsers(ctx)
		if err != nil {
			return d, fmt.Errorf("count the enabled accounts: %w", err)
		}
		d.enabled = n
	}
	return d, nil
}

// names are the directory's names as the journal writes them (aclChanges).
func (d accessDirectory) names() principalNames {
	pn := principalNames{users: make(map[int64]string, len(d.users)), groups: make(map[int64]string, len(d.groups))}
	for id, u := range d.users {
		pn.users[id] = u.Username
	}
	for id, g := range d.groups {
		pn.groups[id] = g.Name
	}
	return pn
}

// accessRuleFields is why rule r cannot be stored, as the fields of 422
// validation, or nil: everyone with entries, more than MaxEntries, then an
// id that names no account (users) or no group (groups), an id <= 0
// included. known reports whether an account or a group exists; nil checks
// only the ids <= 0. Pure.
func accessRuleFields(r addonaccess.Rule, userKnown, groupKnown func(int64) bool) map[string]string {
	switch err := addonaccess.Check(r); {
	case errors.Is(err, addonaccess.ErrEveryoneWithEntries):
		return map[string]string{"everyone": "with_entries"}
	case errors.Is(err, addonaccess.ErrTooMany):
		return map[string]string{"entries": "too_many"}
	}
	fields := map[string]string{}
	for _, id := range r.Users {
		if id <= 0 || (userKnown != nil && !userKnown(id)) {
			fields["users"] = "unknown"
			break
		}
	}
	for _, id := range r.Groups {
		if id <= 0 || (groupKnown != nil && !groupKnown(id)) {
			fields["groups"] = "unknown"
			break
		}
	}
	if len(fields) == 0 {
		return nil
	}
	return fields
}

// readAddonRule reads the stored rule of the component id: everyone without
// a row. The lists are never nil, and sorted.
func readAddonRule(ctx context.Context, q *store.Queries, id string) (addonaccess.Rule, error) {
	if _, err := q.GetAddonAccessRule(ctx, id); errors.Is(err, sql.ErrNoRows) {
		return addonaccess.Normalize(addonaccess.EveryoneRule), nil
	} else if err != nil {
		return addonaccess.Rule{}, fmt.Errorf("access rule of %s: %w", id, err)
	}
	rows, err := q.ListAddonAccessEntries(ctx, id)
	if err != nil {
		return addonaccess.Rule{}, fmt.Errorf("access rule of %s: %w", id, err)
	}
	return ruleOfEntries(rows), nil
}

// ruleOfEntries is the chosen rule of these entries (none: nobody).
func ruleOfEntries(rows []store.ListAddonAccessEntriesRow) addonaccess.Rule {
	r := addonaccess.Rule{}
	for _, e := range rows {
		switch e.PrincipalType {
		case "user":
			r.Users = append(r.Users, e.PrincipalID)
		case "group":
			r.Groups = append(r.Groups, e.PrincipalID)
		}
	}
	return addonaccess.Normalize(r)
}

// countPeople counts the distinct enabled accounts rule r lets in.
func (d accessDirectory) countPeople(ctx context.Context, q *store.Queries, r addonaccess.Rule) (int64, error) {
	if r.Everyone {
		return d.enabled, nil
	}
	if len(r.Users) == 0 && len(r.Groups) == 0 {
		return 0, nil
	}
	n, err := q.CountAddonAccessPeople(ctx, store.CountAddonAccessPeopleParams{UserIds: r.Users, GroupIds: r.Groups})
	if err != nil {
		return 0, fmt.Errorf("count the people of a rule: %w", err)
	}
	return n, nil
}

// accessJSON shapes rule r (normalized) as AddonAccess, with the names of
// d. An entry whose account or group is gone (it cannot stay: the
// triggers of 00040 remove it) is shown by its id.
func (d accessDirectory) accessJSON(ctx context.Context, q *store.Queries, r addonaccess.Rule) (addonAccessJSON, error) {
	out := addonAccessJSON{Everyone: r.Everyone, Users: []addonAccessPersonJSON{}, Groups: []addonAccessGroupJSON{}}
	if !r.Everyone {
		for _, id := range r.Users {
			u, ok := d.users[id]
			p := addonAccessPersonJSON{ID: id, Name: u.Username, Disabled: u.Disabled}
			if !ok {
				p.Name = "#" + strconv.FormatInt(id, 10)
			}
			out.Users = append(out.Users, p)
		}
		for _, id := range r.Groups {
			g, ok := d.groups[id]
			j := addonAccessGroupJSON{ID: id, Name: g.Name, Source: g.Source, DirectoryKind: groupKind(g.Source, g.DirectoryKind),
				DirectoryMissingSince: groupMissingSince(g.Source, g.DirectoryMissingSince)}
			if !ok {
				j.Name, j.Source = "#"+strconv.FormatInt(id, 10), "local"
			}
			out.Groups = append(out.Groups, j)
		}
	}
	n, err := d.countPeople(ctx, q, r)
	if err != nil {
		return addonAccessJSON{}, err
	}
	out.People = n
	return out, nil
}

// accessTarget reads the {id} of an access route: 404 addon_not_found for
// a component this build does not have, 400 addon_for_server for one that
// serves the server. A component not added yet has a rule too (it is
// chosen before the add, so that the add never opens it to everyone).
func (s *Server) accessTarget(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "id")
	admin := s.addonAdmin()
	if admin == nil {
		WriteAddonNotFound(w)
		return "", false
	}
	infos, err := admin.Catalog(r.Context())
	if err != nil {
		s.internalError(w, r, fmt.Errorf("list the addons: %w", err))
		return "", false
	}
	for _, a := range infos {
		if a.ID != id {
			continue
		}
		if a.ForServer {
			writeError(w, http.StatusBadRequest, "addon_for_server", addonForServerMessage)
			return "", false
		}
		return id, true
	}
	WriteAddonNotFound(w)
	return "", false
}

// getAddonAccess: GET /admin/addons/{id}/access (AddonAccessResponse).
func (s *Server) getAddonAccess(w http.ResponseWriter, r *http.Request) {
	id, ok := s.accessTarget(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	rule, err := readAddonRule(ctx, s.q, id)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	d, err := loadAccessDirectory(ctx, s.q)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out, err := d.accessJSON(ctx, s.q, rule)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, addonAccessResponseJSON{ID: id, Access: out})
}

// putAddonAccess: PUT /admin/addons/{id}/access (AddonAccessRequest), the
// rule and its lines of the journal in one transaction. The last to save
// wins; a rule equal to the stored one writes nothing, not even its
// updated_at. Duplicates are dropped; a disabled account may stay listed;
// an account or a group that does not exist is refused.
func (s *Server) putAddonAccess(w http.ResponseWriter, r *http.Request) {
	id, ok := s.accessTarget(w, r)
	if !ok {
		return
	}
	var in addonAccessRequestJSON
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Everyone == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "The request body is not valid JSON for this endpoint.")
		return
	}
	after := addonaccess.Normalize(addonaccess.Rule{Everyone: *in.Everyone, Users: in.Users, Groups: in.Groups})
	if fields := accessRuleFields(after, nil, nil); fields != nil {
		writeValidation(w, addonAccessInvalidMessage, fields)
		return
	}
	ctx := r.Context()
	var out addonAccessJSON
	err := s.withTx(ctx, func(q *store.Queries) error {
		before, err := readAddonRule(ctx, q, id)
		if err != nil {
			return err
		}
		// The ids of both rules only: those after are checked, those of
		// both are named in the journal (a removed entry too).
		d, err := loadAccessDirectoryOf(ctx, q, unionIDs(before.Users, after.Users), unionIDs(before.Groups, after.Groups), after.Everyone)
		if err != nil {
			return err
		}
		if fields := accessRuleFields(after,
			func(id int64) bool { _, ok := d.users[id]; return ok },
			func(id int64) bool { _, ok := d.groups[id]; return ok }); fields != nil {
			return &apiError{status: http.StatusUnprocessableEntity, code: "validation",
				message: addonAccessInvalidMessage, fields: fields}
		}
		if changes := addonaccess.Changes(before, after); len(changes) > 0 {
			if err := writeAddonRule(ctx, q, id, after, s.now().Unix()); err != nil {
				return err
			}
			if err := s.auditAll(ctx, q, r, addonAccessEvents(id, changes, d.names())); err != nil {
				return err
			}
		}
		out, err = d.accessJSON(ctx, q, after)
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, addonAccessResponseJSON{ID: id, Access: out})
}

// unionIDs is a and b together, each id once, sorted. Pure.
func unionIDs(a, b []int64) []int64 {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

// writeAddonRule stores rule r (normalized, checked) of the component id
// with q, the caller's transaction: everyone deletes the row (its entries
// follow by cascade); a chosen rule is the row, then its entries.
func writeAddonRule(ctx context.Context, q *store.Queries, id string, r addonaccess.Rule, now int64) error {
	if r.Everyone {
		if err := q.DeleteAddonAccessRule(ctx, id); err != nil {
			return fmt.Errorf("delete the access rule of %s: %w", id, err)
		}
		return nil
	}
	if err := q.PutAddonAccessRule(ctx, store.PutAddonAccessRuleParams{AddonID: id, UpdatedAt: now}); err != nil {
		return fmt.Errorf("write the access rule of %s: %w", id, err)
	}
	if err := q.DeleteAddonAccessEntries(ctx, id); err != nil {
		return fmt.Errorf("clear the access rule of %s: %w", id, err)
	}
	for _, e := range []struct {
		kind string
		ids  []int64
	}{{"user", r.Users}, {"group", r.Groups}} {
		for _, pid := range e.ids {
			if err := q.InsertAddonAccessEntry(ctx, store.InsertAddonAccessEntryParams{
				AddonID: id, PrincipalType: e.kind, PrincipalID: pid}); err != nil {
				return fmt.Errorf("write an entry of the access rule of %s: %w", id, err)
			}
		}
	}
	return nil
}

// previewAccessRule reads the draft rule of GET .../access/preview:
// everyone=true|false once, user=<id> and group=<id> any number of times,
// nothing else. An error is a query that cannot be read (400). Pure.
func previewAccessRule(query url.Values) (addonaccess.Rule, error) {
	var r addonaccess.Rule
	for key, values := range query {
		switch key {
		case "everyone":
			if len(values) != 1 {
				return r, errors.New("everyone given more than once")
			}
			v, err := strconv.ParseBool(values[0])
			if err != nil || (values[0] != "true" && values[0] != "false") {
				return r, fmt.Errorf("everyone %q", values[0])
			}
			r.Everyone = v
		case "user", "group":
			for _, v := range values {
				n, err := strconv.ParseInt(v, 10, 64)
				if err != nil {
					return r, fmt.Errorf("%s %q", key, v)
				}
				if key == "user" {
					r.Users = append(r.Users, n)
				} else {
					r.Groups = append(r.Groups, n)
				}
			}
		default:
			return r, fmt.Errorf("unknown parameter %q", key)
		}
	}
	if _, ok := query["everyone"]; !ok {
		return r, errors.New("everyone missing")
	}
	return addonaccess.Normalize(r), nil
}

// previewTooMany reports whether the query of a preview names more accounts
// and groups together (user= and group=, each value counted) than a rule
// may hold, addonaccess.MaxEntries. Pure.
func previewTooMany(query url.Values) bool {
	return len(query["user"])+len(query["group"]) > addonaccess.MaxEntries
}

// previewAddonAccess: GET /admin/addons/{id}/access/preview (the draft of
// the card, AddonAccessPreview). It reads and writes no rule: people is
// what the draft would let in, includesYou whether the administrator who
// asks would still be let in, with their groups. An id that names nobody
// lets nobody in; the draft's other errors are PUT's.
func (s *Server) previewAddonAccess(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	// More entries than a rule may hold are refused before anything else is
	// read or sorted, duplicates included: 422 entries:too_many, as PUT.
	if previewTooMany(query) {
		writeValidation(w, addonAccessInvalidMessage, map[string]string{"entries": "too_many"})
		return
	}
	if _, ok := s.accessTarget(w, r); !ok {
		return
	}
	rule, err := previewAccessRule(query)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "The parameters of the preview cannot be read.")
		return
	}
	if fields := accessRuleFields(rule, nil, nil); fields != nil {
		writeValidation(w, addonAccessInvalidMessage, fields)
		return
	}
	ctx := r.Context()
	d := accessDirectory{}
	if rule.Everyone {
		if d, err = loadAccessDirectory(ctx, s.q); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	n, err := d.countPeople(ctx, s.q, rule)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	me := addonaccess.Person{UserID: currentSession(r).user.ID}
	if addonaccess.NeedsGroups(rule, me.UserID) {
		if me.GroupIDs, err = s.q.ListUserGroupIDs(ctx, me.UserID); err != nil {
			s.internalError(w, r, fmt.Errorf("groups of account %d: %w", me.UserID, err))
			return
		}
	}
	writeJSON(w, http.StatusOK, addonAccessPreviewJSON{People: n, IncludesYou: addonaccess.Allowed(rule, me)})
}

// userAddons: GET /admin/users/{id}/addons (UserAddonsResponse): the
// components that serve people and are added (running, in error or
// waiting for Tools, as the Components page shows them), sorted by id,
// and whether the account may use each. 404 not_found for an unknown
// account, as PATCH /admin/users/{id}.
func (s *Server) userAddons(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(r)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "No such user.")
		return
	}
	ctx := r.Context()
	_, err := s.q.GetUserByID(ctx, uid)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "No such user.")
		return
	} else if err != nil {
		s.internalError(w, r, err)
		return
	}
	var infos []AddonInfo
	if admin := s.addonAdmin(); admin != nil {
		if infos, err = admin.Catalog(ctx); err != nil {
			s.internalError(w, r, fmt.Errorf("list the addons: %w", err))
			return
		}
	}
	list := s.adminAddonsWith(infos, s.toolsState)
	out := userAddonsJSON{Addons: []userAddonJSON{}}
	gate, err := s.addonGateFor(ctx, uid)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	for _, a := range list.Addons {
		if a.Audience != audiencePeople || !addonAddedState(a.State) {
			continue
		}
		allowed, err := gate.allowed(ctx, a.ID)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		out.Addons = append(out.Addons, userAddonJSON{ID: a.ID, Allowed: allowed})
	}
	writeJSON(w, http.StatusOK, out)
}

// addonAddedState reports whether a state of the Components page is an
// added component: running, waiting for Tools, or in error.
func addonAddedState(state *string) bool {
	if state == nil {
		return false
	}
	switch *state {
	case "added", "waiting_tools", "error":
		return true
	}
	return false
}

// fillAddonAccess sets the access of each component of list that serves
// people: the rules, the accounts and the groups read once, then one count
// for each component that has a rule.
func (s *Server) fillAddonAccess(ctx context.Context, list *adminAddonsJSON) error {
	people := false
	for _, a := range list.Addons {
		people = people || a.Audience == audiencePeople
	}
	if !people {
		return nil
	}
	rows, err := s.q.ListAddonAccessRules(ctx)
	if err != nil {
		return fmt.Errorf("access rules: %w", err)
	}
	rules := addonAccessFromRows(rows)
	d, err := loadAccessDirectory(ctx, s.q)
	if err != nil {
		return err
	}
	for i, a := range list.Addons {
		if a.Audience != audiencePeople {
			continue
		}
		rule, ok := rules[a.ID]
		if !ok {
			rule = addonaccess.EveryoneRule
		}
		access, err := d.accessJSON(ctx, s.q, addonaccess.Normalize(rule))
		if err != nil {
			return err
		}
		list.Addons[i].Access = &access
	}
	return nil
}
