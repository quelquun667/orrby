package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/sharing"
)

// Administration > Groups (#272): GET, POST, PATCH and DELETE /admin/groups.
// The contract is in web/src/lib/api/types.ts, "Teams: groups". Local
// groups only until v0.7: a directory group keeps its name and members (409
// group_from_directory).

var (
	errGroupNotFound      = &apiError{status: http.StatusNotFound, code: "not_found", message: "No such group."}
	errGroupFromDirectory = &apiError{status: http.StatusConflict, code: "group_from_directory",
		message: "A group of the directory keeps its name and members here."}
)

// teamQuotaJSON is QuotaSettings: the quota settings of a group or a team
// space, as stored (null: not set here).
type teamQuotaJSON struct {
	Bytes        *int64  `json:"bytes"`
	Unlimited    bool    `json:"unlimited"`
	AlertPercent *int64  `json:"alertPercent"`
	FullMode     *string `json:"fullMode"`
}

func teamQuotaOf(bytes sql.NullInt64, unlimited bool, alert sql.NullInt64, mode sql.NullString) teamQuotaJSON {
	q := teamQuotaJSON{Unlimited: unlimited}
	if bytes.Valid {
		q.Bytes = &bytes.Int64
	}
	if alert.Valid {
		q.AlertPercent = &alert.Int64
	}
	if mode.Valid {
		q.FullMode = &mode.String
	}
	return q
}

type groupJSON struct {
	ID             int64         `json:"id"`
	Name           string        `json:"name"`
	Source         string        `json:"source"`
	DirectoryKind  string        `json:"directoryKind,omitempty"`
	MemberCount    int64         `json:"memberCount"`
	Quota          teamQuotaJSON `json:"quota"`
	LinkPermission string        `json:"linkPermission"`
	CreatedAt      string        `json:"createdAt"`
	// DirectoryMissingSince: since when the directory no longer lists this
	// synced group (#306); absent for a local group or a listed one.
	DirectoryMissingSince string `json:"directoryMissingSince,omitempty"`
}

// groupMissingSince is the directoryMissingSince of a group: only a synced
// group the directory no longer lists has one. Pure.
// groupKind is the kind of directory of a directory's group ("ldap",
// "entra"), "" for a local one.
func groupKind(source, kind string) string {
	if source != "ldap" {
		return ""
	}
	return kind
}

func groupMissingSince(source string, since sql.NullInt64) string {
	if source != "ldap" || !since.Valid {
		return ""
	}
	return isoTime(since.Int64)
}

type groupMemberJSON struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Disabled bool   `json:"disabled"`
	Source   string `json:"source"`
}

type groupAccessJSON struct {
	SpaceID   int64   `json:"spaceId"`
	SpaceName string  `json:"spaceName"`
	NodeID    *string `json:"nodeId"`
	Path      string  `json:"path"`
	Level     string  `json:"level"`
}

type groupDetailJSON struct {
	groupJSON
	Members []groupMemberJSON `json:"members"`
	Access  []groupAccessJSON `json:"access"`
}

// groupRequest is CreateGroupRequest and UpdateGroupRequest: a field not
// sent (or null) stays as it is.
type groupRequest struct {
	Name           *string         `json:"name"`
	MemberIDs      *[]int64        `json:"memberIds"`
	Quota          json.RawMessage `json:"quota"`
	LinkPermission *string         `json:"linkPermission"`
}

func groupLinkSetting(ctx context.Context, q *store.Queries, id int64) (string, error) {
	s, err := q.GetLinkPermission(ctx, store.GetLinkPermissionParams{PrincipalKind: "group", PrincipalID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return string(sharing.SettingDefault), nil
	}
	return s, err
}

func groupOf(ctx context.Context, q *store.Queries, g store.Group, members int64) (groupJSON, error) {
	link, err := groupLinkSetting(ctx, q, g.ID)
	if err != nil {
		return groupJSON{}, err
	}
	return groupJSON{
		ID: g.ID, Name: g.Name, Source: g.Source, DirectoryKind: groupKind(g.Source, g.DirectoryKind), MemberCount: members,
		Quota:          teamQuotaOf(g.QuotaBytes, g.QuotaUnlimited, g.QuotaAlertPercent, g.QuotaFullMode),
		LinkPermission: link, CreatedAt: isoTime(g.CreatedAt),
		DirectoryMissingSince: groupMissingSince(g.Source, g.DirectoryMissingSince),
	}, nil
}

// groupDetail reads a group with its members and where it has access.
func groupDetail(ctx context.Context, q *store.Queries, id int64) (groupDetailJSON, error) {
	g, err := q.GetGroup(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return groupDetailJSON{}, errGroupNotFound
	}
	if err != nil {
		return groupDetailJSON{}, err
	}
	members, err := q.ListGroupMembers(ctx, id)
	if err != nil {
		return groupDetailJSON{}, err
	}
	j, err := groupOf(ctx, q, g, int64(len(members)))
	if err != nil {
		return groupDetailJSON{}, err
	}
	out := groupDetailJSON{groupJSON: j, Members: []groupMemberJSON{}, Access: []groupAccessJSON{}}
	for _, m := range members {
		out.Members = append(out.Members, groupMemberJSON{ID: m.ID, Username: m.Username, Disabled: m.Disabled, Source: m.Source})
	}
	rows, err := q.ListGroupAccess(ctx, id)
	if err != nil {
		return groupDetailJSON{}, err
	}
	for _, r := range rows {
		a := groupAccessJSON{SpaceID: r.SpaceID, SpaceName: r.SpaceName, Level: r.Level}
		if r.NodeID.Valid {
			path, live, err := nodePathFromRoot(ctx, q, r.NodeID.String)
			if err != nil {
				return groupDetailJSON{}, err
			}
			if !live {
				continue
			}
			a.NodeID, a.Path = &r.NodeID.String, path
		}
		out.Access = append(out.Access, a)
	}
	return out, nil
}

// nodePathFromRoot is the path of a folder from its space's root ("A/B");
// live is false when it or a folder above it is in the trash.
func nodePathFromRoot(ctx context.Context, q *store.Queries, id string) (string, bool, error) {
	var names []string
	for range 4096 {
		n, err := q.GetNode(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		if n.DeletedAt.Valid {
			return "", false, nil
		}
		names = append([]string{n.Name}, names...)
		if !n.ParentID.Valid {
			break
		}
		id = n.ParentID.String
	}
	return strings.Join(names, "/"), true, nil
}

func (s *Server) listGroups(w http.ResponseWriter, r *http.Request) {
	rows, err := s.q.ListGroups(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]groupJSON, 0, len(rows))
	for _, row := range rows {
		g := store.Group{ID: row.ID, Name: row.Name, Source: row.Source, DirectoryKind: row.DirectoryKind, CreatedAt: row.CreatedAt,
			QuotaBytes: row.QuotaBytes, QuotaUnlimited: row.QuotaUnlimited,
			QuotaAlertPercent: row.QuotaAlertPercent, QuotaFullMode: row.QuotaFullMode,
			DirectoryMissingSince: row.DirectoryMissingSince}
		j, err := groupOf(r.Context(), s.q, g, row.MemberCount)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, map[string][]groupJSON{"groups": out})
}

func groupIDParam(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id, err == nil && id > 0
}

func (s *Server) getGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := groupIDParam(r)
	if !ok {
		s.writeTxError(w, r, errGroupNotFound)
		return
	}
	out, err := groupDetail(r.Context(), s.q, id)
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// checkGroupRequest judges the fields that need no transaction; name is
// the trimmed name when one was sent.
func checkGroupRequest(req groupRequest, creating bool) (name string, link sharing.Setting, fields map[string]string) {
	fields = map[string]string{}
	switch {
	case req.Name != nil:
		var code string
		if name, code = teamNameCheck(*req.Name, true); code != "" {
			fields["name"] = code
		}
	case creating:
		fields["name"] = auth.FieldRequired
	}
	if req.LinkPermission != nil {
		var ok bool
		if link, ok = sharing.ParseSetting(*req.LinkPermission); !ok {
			fields["linkPermission"] = auth.FieldInvalid
		}
	}
	return name, link, fields
}

// saveGroup writes a group's name, members and "Create links" in the
// caller's transaction; g is the group as it is (zero ID: being created).
func saveGroup(ctx context.Context, q *store.Queries, g store.Group, req groupRequest, name string, link sharing.Setting) (int64, error) {
	if req.Name != nil || req.MemberIDs != nil {
		if g.ID != 0 && g.Source != "local" {
			return 0, errGroupFromDirectory
		}
	}
	if req.Name != nil {
		all, err := q.ListGroups(ctx)
		if err != nil {
			return 0, err
		}
		others := make([]teamNamed, 0, len(all))
		for _, o := range all {
			others = append(others, teamNamed{ID: o.ID, Name: o.Name})
		}
		if teamNameTaken(name, others, g.ID) {
			return 0, &apiError{message: "This name is taken.", fields: map[string]string{"name": auth.FieldTaken}}
		}
	}
	if req.MemberIDs != nil {
		users, err := q.ListUsers(ctx)
		if err != nil {
			return 0, err
		}
		known := make(map[int64]bool, len(users))
		for _, u := range users {
			known[u.ID] = true
		}
		if !teamIDsKnown(*req.MemberIDs, known) {
			return 0, &apiError{message: "Some fields are invalid.", fields: map[string]string{"memberIds": auth.FieldInvalid}}
		}
	}
	id := g.ID
	switch {
	case id == 0:
		created, err := q.CreateGroup(ctx, name)
		if err != nil {
			return 0, err
		}
		id = created.ID
	case req.Name != nil:
		if _, err := q.RenameGroup(ctx, store.RenameGroupParams{Name: name, ID: id}); err != nil {
			return 0, err
		}
	}
	if err := applyGroupQuota(ctx, q, id, req.Quota); err != nil {
		return 0, err
	}
	if req.MemberIDs != nil {
		rows, err := q.ListGroupMembers(ctx, id)
		if err != nil {
			return 0, err
		}
		current := make([]int64, 0, len(rows))
		for _, m := range rows {
			current = append(current, m.ID)
		}
		add, remove := teamMemberDiff(current, *req.MemberIDs)
		for _, uid := range add {
			if err := q.AddGroupMember(ctx, store.AddGroupMemberParams{GroupID: id, UserID: uid}); err != nil {
				return 0, err
			}
		}
		for _, uid := range remove {
			if _, err := q.RemoveGroupMember(ctx, store.RemoveGroupMemberParams{GroupID: id, UserID: uid}); err != nil {
				return 0, err
			}
		}
	}
	if req.LinkPermission != nil {
		var err error
		if link == sharing.SettingDefault {
			err = q.DeleteLinkPermission(ctx, store.DeleteLinkPermissionParams{PrincipalKind: "group", PrincipalID: id})
		} else {
			err = q.SetLinkPermission(ctx, store.SetLinkPermissionParams{PrincipalKind: "group", PrincipalID: id, Setting: string(link)})
		}
		if err != nil {
			return 0, err
		}
	}
	return id, nil
}

func (s *Server) createGroup(w http.ResponseWriter, r *http.Request) {
	var req groupRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	name, link, fields := checkGroupRequest(req, true)
	if len(fields) > 0 {
		writeValidation(w, "Some fields are invalid.", fields)
		return
	}
	var out groupDetailJSON
	err := s.withTx(r.Context(), func(q *store.Queries) error {
		id, err := saveGroup(r.Context(), q, store.Group{}, req, name, link)
		if err != nil {
			return err
		}
		if err := s.auditGroupSaved(r.Context(), q, r, groupAudit{}, id); err != nil { // #277
			return err
		}
		out, err = groupDetail(r.Context(), q, id)
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	// Its members reach its team spaces: their kept Home answers go.
	s.forgetAllHomes(r.Context())
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) updateGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := groupIDParam(r)
	if !ok {
		s.writeTxError(w, r, errGroupNotFound)
		return
	}
	var req groupRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	name, link, fields := checkGroupRequest(req, false)
	if len(fields) > 0 {
		writeValidation(w, "Some fields are invalid.", fields)
		return
	}
	var out groupDetailJSON
	err := s.withTx(r.Context(), func(q *store.Queries) error {
		g, err := q.GetGroup(r.Context(), id)
		if errors.Is(err, sql.ErrNoRows) {
			return errGroupNotFound
		}
		if err != nil {
			return err
		}
		before, err := readGroupAudit(r.Context(), q, id) // #277
		if err != nil {
			return err
		}
		if _, err := saveGroup(r.Context(), q, g, req, name, link); err != nil {
			return err
		}
		if err := s.auditGroupSaved(r.Context(), q, r, before, id); err != nil { // #277
			return err
		}
		out, err = groupDetail(r.Context(), q, id)
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	// Members may have come or gone: their kept Home answers go.
	s.forgetAllHomes(r.Context())
	writeJSON(w, http.StatusOK, out)
}

// deleteGroup takes the group's memberships, access entries, "Create
// links" setting and file type rules with it (migration 00032).
func (s *Server) deleteGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := groupIDParam(r)
	if !ok {
		s.writeTxError(w, r, errGroupNotFound)
		return
	}
	err := s.withTx(r.Context(), func(q *store.Queries) error {
		g, err := q.GetGroup(r.Context(), id)
		if errors.Is(err, sql.ErrNoRows) {
			return errGroupNotFound
		}
		if err != nil {
			return err
		}
		// A directory group is not deleted here: the directory sync owns it,
		// and it would come back under a new id without its access (#272,
		// v0.7).
		if !groupDeletable(g) {
			return errGroupFromDirectory
		}
		if err := s.audit(r.Context(), q, r, audit.Event{Action: audit.GroupDelete, Target: groupTarget(g)}); err != nil { // #277
			return err
		}
		n, err := q.DeleteGroup(r.Context(), id)
		if err == nil && n == 0 {
			return errGroupNotFound
		}
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	// Its members lose what it gave: their kept Home answers go (#272).
	s.forgetAllHomes(r.Context())
	w.WriteHeader(http.StatusNoContent)
}
