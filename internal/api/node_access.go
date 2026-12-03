package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

// Per-folder permissions and effective access (#273): GET and PUT
// /nodes/{id}/access, GET /nodes/{id}/access/explain?user=, and
// GET /admin/users/{id}/access?space=. The levels come from internal/access
// (Effective, Explain, MayManage, CopyInherited), never from a copy here.

var (
	errAccessInTrash = &apiError{status: http.StatusConflict, code: "in_trash", message: "This item is in the trash."}
	errAccessForbid  = &apiError{status: http.StatusForbidden, code: "forbidden", message: "You need full control to change the permissions."}
	// Same status and code as errAccessForbid: only the words differ, for the
	// owner of a personal space (owner's decision, 2026-12-03).
	errAccessPersonal = &apiError{status: http.StatusForbidden, code: "forbidden", message: "Permissions cannot be changed in a personal space."}
	errAccessToken    = &apiError{status: http.StatusForbidden, code: "token_not_allowed", message: "An API token cannot do this."}
)

// accessByToken reports whether the request is made with an API token
// (Authorization: Bearer). The token's own checks are #276's; this guard
// keeps every permissions route (GET and PUT /nodes/{id}/access, explain,
// /principals) closed to a token whatever the order of the middlewares
// (owner's decision, 2026-11-25). Once #276 is merged, it should read the
// flag its middleware sets on the session instead of the header.
func accessByToken(r *http.Request) bool {
	h := r.Header.Get("Authorization")
	return len(h) >= 7 && strings.EqualFold(h[:7], "bearer ")
}

type principalJSON struct {
	Kind string `json:"kind"`
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type accessEntryJSON struct {
	Principal principalJSON `json:"principal"`
	Level     string        `json:"level"`
}

type inheritedEntryJSON struct {
	accessEntryJSON
	FromNodeID *string `json:"fromNodeId"`
	FromName   string  `json:"fromName"`
}

type nodeAccessJSON struct {
	NodeID    string               `json:"nodeId"`
	SpaceID   int64                `json:"spaceId"`
	Inherit   bool                 `json:"inherit"`
	Hidden    bool                 `json:"hidden"`
	Entries   []accessEntryJSON    `json:"entries"`
	Inherited []inheritedEntryJSON `json:"inherited"`
	CanChange bool                 `json:"canChange"`
	// Level is the caller's own effective level on the node.
	Level string `json:"level"`
	// Mounted says the node is in a mounted space, whose permissions follow
	// the folders' paths (the window says so).
	Mounted bool `json:"mounted"`
}

// ownAccessJSON is GET /nodes/{id}/access for a caller who may not change
// the permissions: their own level, and no name of anyone (owner's
// decision, 2026-11-25: the entries name people and groups, which only
// "Full control" or an administrator may read, as GET /principals).
type ownAccessJSON struct {
	NodeID    string `json:"nodeId"`
	SpaceID   int64  `json:"spaceId"`
	CanChange bool   `json:"canChange"`
	Level     string `json:"level"`
}

type accessEntryRequest struct {
	Principal struct {
		Kind string `json:"kind"`
		ID   int64  `json:"id"`
	} `json:"principal"`
	Level string `json:"level"`
}

type updateNodeAccessRequest struct {
	Inherit *bool                `json:"inherit"`
	Hidden  *bool                `json:"hidden"`
	Entries []accessEntryRequest `json:"entries"`
	OnCut   string               `json:"onCut"`
}

// principalNames gives the names of every person and group, for the
// entries of a node (a handful of rows on a home or team server).
type principalNames struct {
	users  map[int64]string
	groups map[int64]string
}

func loadPrincipalNames(ctx context.Context, q *store.Queries) (principalNames, error) {
	pn := principalNames{users: map[int64]string{}, groups: map[int64]string{}}
	users, err := q.ListUsers(ctx)
	if err != nil {
		return pn, fmt.Errorf("list users: %w", err)
	}
	for _, u := range users {
		pn.users[u.ID] = u.Username
	}
	groups, err := q.ListGroups(ctx)
	if err != nil {
		return pn, fmt.Errorf("list groups: %w", err)
	}
	for _, g := range groups {
		pn.groups[g.ID] = g.Name
	}
	return pn, nil
}

func (pn principalNames) of(e access.Entry) principalJSON {
	if e.Type == access.Group {
		return principalJSON{Kind: "group", ID: e.ID, Name: pn.groups[e.ID]}
	}
	return principalJSON{Kind: "user", ID: e.ID, Name: pn.users[e.ID]}
}

// chainStep names the node at index i of a node's chain: 0 is the node,
// then its folders up to the space root (nil id, the space's name).
func chainStep(na nodeAccess, i int) (*string, string) {
	path := na.Parent.Path
	switch {
	case i == 0:
		return &na.Node.ID, na.Node.Name
	case i <= len(path):
		n := path[len(path)-i]
		return &n.ID, n.Name
	}
	return nil, na.Parent.Space.Name
}

// resolveAccessNode resolves a node for the access routes: 404 for one the
// caller may not see (accessNode: read at least, not hidden), 409 in_trash
// for a trashed one they would find in their trash.
func resolveAccessNode(ctx context.Context, q *store.Queries, u store.User, id string) (nodeAccess, error) {
	na, err := accessNode(ctx, q, u, id)
	if !errors.Is(err, errNodeNotFound) {
		return na, err
	}
	if n, gerr := q.GetNode(ctx, id); gerr == nil && n.DeletedAt.Valid {
		if _, terr := accessTrashItem(ctx, q, u, id); terr == nil {
			return na, errAccessInTrash
		}
	}
	return na, err
}

// mayManage is access.MayManage for the caller on a resolved node.
func mayManage(na nodeAccess) bool {
	return access.MayManage(na.Parent.Person, spaceRules(na.Parent.Space), na.Chain)
}

// accessRefusal is the refusal of a change of permissions (or of its
// explanation) for a caller who may not manage the node: the personal-space
// words for the owner of the space (access.InOwnPersonalSpace), the plain
// ones for anyone else.
func accessRefusal(na nodeAccess) *apiError {
	if access.InOwnPersonalSpace(na.Parent.Person, spaceRules(na.Parent.Space)) {
		return errAccessPersonal
	}
	return errAccessForbid
}

// nodeAccessOf builds the answer of GET /nodes/{id}/access: the entries
// for whoever may change them, the caller's own level for anyone else.
func nodeAccessOf(na nodeAccess, pn principalNames, canChange bool) any {
	if !canChange {
		return ownAccessJSON{NodeID: na.Node.ID, SpaceID: na.Node.SpaceID, Level: na.Level.String()}
	}
	out := nodeAccessJSON{
		NodeID: na.Node.ID, SpaceID: na.Node.SpaceID,
		Inherit: na.Node.InheritAcl, Hidden: na.Node.HiddenWithoutAccess,
		Entries: []accessEntryJSON{}, Inherited: []inheritedEntryJSON{},
		CanChange: true, Level: na.Level.String(), Mounted: na.Parent.Space.Type == "mounted",
	}
	for _, e := range na.Chain[0].Entries {
		out.Entries = append(out.Entries, accessEntryJSON{Principal: pn.of(e), Level: e.Level.String()})
	}
	entries, at := access.Inherited(na.Chain)
	for i, e := range entries {
		id, name := chainStep(na, at[i])
		out.Inherited = append(out.Inherited, inheritedEntryJSON{
			accessEntryJSON: accessEntryJSON{Principal: pn.of(e), Level: e.Level.String()},
			FromNodeID:      id, FromName: name,
		})
	}
	return out
}

func (s *Server) getNodeAccess(w http.ResponseWriter, r *http.Request) {
	if accessByToken(r) {
		s.writeTxError(w, r, errAccessToken)
		return
	}
	ctx := r.Context()
	u := currentSession(r).user
	na, err := resolveAccessNode(ctx, s.q, u, chi.URLParam(r, "id"))
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	pn, err := loadPrincipalNames(ctx, s.q)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, nodeAccessOf(na, pn, mayManage(na)))
}

// checkAccessEntries turns the requested entries into access entries: 422
// fields.entries invalid for an unknown kind or level, one named twice, or
// a person or group that does not exist (exists answers that), and for the
// level "none": an entry gives, it never takes away (no deny, as NTFS
// without deny entries), so a "none" would only look like a refusal; an
// inherited access goes by cutting the inheritance (owner's decision,
// 2026-11-25). Pure but for exists.
func checkAccessEntries(req []accessEntryRequest, exists func(access.PrincipalType, int64) (bool, error)) ([]access.Entry, error) {
	invalid := &apiError{status: http.StatusUnprocessableEntity, code: "validation",
		message: "Check the permissions.", fields: map[string]string{"entries": "invalid"}}
	out := make([]access.Entry, 0, len(req))
	seen := map[access.Entry]bool{}
	for _, e := range req {
		var pt access.PrincipalType
		switch e.Principal.Kind {
		case "user":
			pt = access.User
		case "group":
			pt = access.Group
		default:
			return nil, invalid
		}
		level, err := access.ParseLevel(e.Level)
		if err != nil || level == access.None {
			return nil, invalid
		}
		k := access.Entry{Type: pt, ID: e.Principal.ID}
		if seen[k] {
			return nil, invalid
		}
		seen[k] = true
		ok, err := exists(pt, e.Principal.ID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, invalid
		}
		out = append(out, access.Entry{Type: pt, ID: e.Principal.ID, Level: level})
	}
	return out, nil
}

func principalExists(ctx context.Context, q *store.Queries) func(access.PrincipalType, int64) (bool, error) {
	return func(pt access.PrincipalType, id int64) (bool, error) {
		var err error
		if pt == access.Group {
			_, err = q.GetGroup(ctx, id)
		} else {
			_, err = q.GetUserByID(ctx, id)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
}

func (s *Server) putNodeAccess(w http.ResponseWriter, r *http.Request) {
	if accessByToken(r) {
		s.writeTxError(w, r, errAccessToken)
		return
	}
	var req updateNodeAccessRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	u := currentSession(r).user
	id := chi.URLParam(r, "id")
	var out any
	// The node is resolved and the caller's right checked before the body:
	// a hidden or unknown node answers 404 whatever the body holds, so a
	// 422 never tells that it exists (owner's decision, 2026-11-25).
	err := s.withTx(ctx, func(q *store.Queries) error {
		na, err := resolveAccessNode(ctx, q, u, id)
		if err != nil {
			return err
		}
		if !mayManage(na) {
			return accessRefusal(na)
		}
		if na.Parent.Space.Type == "mounted" {
			if _, err := s.openMount(na.Node.SpaceID); err != nil {
				return errSpaceOffline
			}
		}
		if req.Inherit == nil || req.Hidden == nil {
			return &apiError{status: http.StatusUnprocessableEntity, code: "validation",
				message: "Check the permissions.", fields: map[string]string{"inherit": "required"}}
		}
		entries, err := checkAccessEntries(req.Entries, principalExists(ctx, q))
		if err != nil {
			return err
		}
		cutting := na.Node.InheritAcl && !*req.Inherit
		switch {
		case cutting && req.OnCut == "copy":
			inherited, _ := access.Inherited(na.Chain)
			entries = access.CopyInherited(entries, inherited)
		case cutting && req.OnCut == "empty":
		case cutting:
			return &apiError{status: http.StatusUnprocessableEntity, code: "validation",
				message: "Say what the folder keeps.", fields: map[string]string{"onCut": "required"}}
		}
		if err := s.auditNodeAccess(ctx, q, r, na, entries, *req.Inherit, *req.Hidden); err != nil { // #277
			return err
		}
		node := sql.NullString{String: na.Node.ID, Valid: true}
		if err := q.DeleteNodeACL(ctx, store.DeleteNodeACLParams{SpaceID: na.Node.SpaceID, NodeID: node}); err != nil {
			return fmt.Errorf("delete entries of %s: %w", na.Node.ID, err)
		}
		for _, e := range entries {
			kind := "user"
			if e.Type == access.Group {
				kind = "group"
			}
			if err := q.InsertNodeACL(ctx, store.InsertNodeACLParams{SpaceID: na.Node.SpaceID, NodeID: node,
				PrincipalType: kind, PrincipalID: e.ID, Level: e.Level.String()}); err != nil {
				return fmt.Errorf("insert entry of %s: %w", na.Node.ID, err)
			}
		}
		if _, err := q.SetNodeAccessFlags(ctx, store.SetNodeAccessFlagsParams{
			InheritAcl: *req.Inherit, HiddenWithoutAccess: *req.Hidden, ID: na.Node.ID}); err != nil {
			return fmt.Errorf("set flags of %s: %w", na.Node.ID, err)
		}
		// Read it all again: the caller may have cut their own access, and
		// the answer says what they can still do (404 when nothing).
		after, err := accessNode(ctx, q, u, id)
		if errors.Is(err, errNodeNotFound) {
			out = ownAccessJSON{NodeID: na.Node.ID, SpaceID: na.Node.SpaceID, Level: access.None.String()}
			return nil
		}
		if err != nil {
			return err
		}
		pn, err := loadPrincipalNames(ctx, q)
		if err != nil {
			return err
		}
		out = nodeAccessOf(after, pn, mayManage(after))
		return nil
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type effectiveAccessJSON struct {
	UserID  int64          `json:"userId"`
	NodeID  string         `json:"nodeId"`
	Level   string         `json:"level"`
	Source  map[string]any `json:"source"`
	StopsAt *struct {
		NodeID string `json:"nodeId"`
		Name   string `json:"name"`
	} `json:"stopsAt"`
	Groups []groupRefJSON `json:"groups"`
	Hidden bool           `json:"hidden"`
}

type groupRefJSON struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// explainFor builds the answer of explain for person on a resolved node:
// the level is capped to read in a read-only space, as every route does.
func explainFor(na nodeAccess, person access.Person, pn principalNames) effectiveAccessJSON {
	ex := access.Explain(person, spaceRules(na.Parent.Space), na.Chain)
	level := ex.Level
	if na.Parent.Space.ReadOnly && level > access.Read {
		level = access.Read
	}
	out := effectiveAccessJSON{UserID: person.UserID, NodeID: na.Node.ID, Level: level.String(),
		Groups: []groupRefJSON{}, Hidden: ex.Hidden}
	switch ex.Source {
	case access.SourceEntry:
		id, name := chainStep(na, ex.At)
		out.Source = map[string]any{"kind": "entry", "principal": pn.of(ex.Entry), "fromNodeId": id, "fromName": name}
	case access.SourceOwner:
		out.Source = map[string]any{"kind": "owner"}
	case access.SourceAdmin:
		out.Source = map[string]any{"kind": "admin"}
	default:
		out.Source = map[string]any{"kind": "none"}
	}
	if ex.StopsAt >= 0 {
		id, name := chainStep(na, ex.StopsAt)
		out.StopsAt = &struct {
			NodeID string `json:"nodeId"`
			Name   string `json:"name"`
		}{NodeID: *id, Name: name}
	}
	for _, g := range ex.Groups {
		out.Groups = append(out.Groups, groupRefJSON{ID: g, Name: pn.groups[g]})
	}
	return out
}

func (s *Server) explainNodeAccess(w http.ResponseWriter, r *http.Request) {
	if accessByToken(r) {
		s.writeTxError(w, r, errAccessToken)
		return
	}
	ctx := r.Context()
	u := currentSession(r).user
	na, err := resolveAccessNode(ctx, s.q, u, chi.URLParam(r, "id"))
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	if !mayManage(na) {
		s.writeTxError(w, r, accessRefusal(na))
		return
	}
	targetID, perr := strconv.ParseInt(r.URL.Query().Get("user"), 10, 64)
	target, err := s.q.GetUserByID(ctx, targetID)
	if perr != nil || errors.Is(err, sql.ErrNoRows) {
		s.writeTxError(w, r, errNodeNotFound)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	person, err := personOf(ctx, s.q, target)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	pn, err := loadPrincipalNames(ctx, s.q)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, explainFor(na, person, pn))
}

type userAccessItemJSON struct {
	SpaceID int64   `json:"spaceId"`
	NodeID  *string `json:"nodeId"`
	Name    string  `json:"name"`
	Path    string  `json:"path"`
	Level   string  `json:"level"`
}

// adminUserAccess answers GET /admin/users/{id}/access?space=: the person's
// level on the root of a space and on each of its nodes that have entries
// of their own, cut the inheritance or hide themselves.
func (s *Server) adminUserAccess(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, uerr := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	target, err := s.q.GetUserByID(ctx, userID)
	if uerr != nil || errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "No such account.")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	spaceID, serr := strconv.ParseInt(r.URL.Query().Get("space"), 10, 64)
	sp, err := s.q.GetSpace(ctx, spaceID)
	if serr != nil || errors.Is(err, sql.ErrNoRows) {
		s.writeTxError(w, r, errNodeNotFound)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	items, err := s.userAccessItems(ctx, target, sp)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) userAccessItems(ctx context.Context, target store.User, sp store.Space) ([]userAccessItemJSON, error) {
	person, err := personOf(ctx, s.q, target)
	if err != nil {
		return nil, err
	}
	entries, err := s.q.ListSpaceACL(ctx, sp.ID)
	if err != nil {
		return nil, fmt.Errorf("list access entries of space %d: %w", sp.ID, err)
	}
	ix := newACLIndex(entries)
	items := []userAccessItemJSON{{SpaceID: sp.ID, Name: sp.Name, Path: "/",
		Level: levelIn(person, sp, ix.chain(nil)).String()}}
	nodes, err := s.q.ListAccessNodes(ctx, sp.ID)
	if err != nil {
		return nil, fmt.Errorf("access nodes of space %d: %w", sp.ID, err)
	}
	for _, n := range nodes {
		path, err := s.q.NodeAncestors(ctx, n.ID)
		if err != nil {
			return nil, fmt.Errorf("ancestors of %s: %w", n.ID, err)
		}
		names := make([]string, 0, len(path))
		for _, p := range path {
			names = append(names, p.Name)
		}
		id := n.ID
		items = append(items, userAccessItemJSON{SpaceID: sp.ID, NodeID: &id, Name: n.Name,
			Path: "/" + strings.Join(names, "/"), Level: levelIn(person, sp, ix.chain(path)).String()})
	}
	return items, nil
}
