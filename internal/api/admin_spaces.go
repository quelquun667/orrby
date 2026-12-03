package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/history"
	"github.com/quelquun667/orrby/internal/quota"
)

// Administration > Team spaces (#272): GET, POST, PATCH, DELETE
// /admin/spaces and POST /admin/spaces/{id}/restore. The contract is in
// web/src/lib/api/types.ts, "Teams: team spaces". A team space is a managed
// space without an owner. Deleting one is soft (owner's decision,
// 2026-11-25): spaces.deleted_at is set and nothing else; GetSpace and
// ListSpaces leave it out, so it is gone from every route; it is restored
// within 30 days, then purgeDeletedTeamSpaces deletes it for good.

var (
	errTeamSpaceNotFound = &apiError{status: http.StatusNotFound, code: "not_found", message: "No such team space."}
	errSpaceConfirm      = &apiError{status: http.StatusConflict, code: "space_confirm_mismatch",
		message: "Type the name of the space to delete it."}
	errSpaceNameTaken = &apiError{status: http.StatusConflict, code: "space_name_taken",
		message: "A space of the same name was created since: rename that one first."}
)

type teamPrincipalJSON struct {
	Kind string `json:"kind"`
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type teamEntryJSON struct {
	Principal teamPrincipalJSON `json:"principal"`
	Level     string            `json:"level"`
}

type teamSpaceJSON struct {
	ID             int64               `json:"id"`
	Name           string              `json:"name"`
	CreatedAt      string              `json:"createdAt"`
	UsedBytes      int64               `json:"usedBytes"`
	Quota          teamQuotaJSON       `json:"quota"`
	EffectiveQuota *effectiveQuotaJSON `json:"effectiveQuota"`
	Access         []teamEntryJSON     `json:"access"`
	DeletedAt      *string             `json:"deletedAt"`
	PurgeAt        *string             `json:"purgeAt"`
}

type teamSpaceRequest struct {
	Name   *string         `json:"name"`
	Access *[]teamEntry    `json:"access"`
	Quota  json.RawMessage `json:"quota"`
}

// teamDirectory names the people and groups of the access entries.
type teamDirectory struct {
	users, groups map[int64]string
}

func readTeamDirectory(ctx context.Context, q *store.Queries) (teamDirectory, error) {
	d := teamDirectory{users: map[int64]string{}, groups: map[int64]string{}}
	users, err := q.ListUsers(ctx)
	if err != nil {
		return d, err
	}
	for _, u := range users {
		d.users[u.ID] = u.Username
	}
	groups, err := q.ListGroups(ctx)
	if err != nil {
		return d, err
	}
	for _, g := range groups {
		d.groups[g.ID] = g.Name
	}
	return d, nil
}

func (d teamDirectory) known() (users, groups map[int64]bool) {
	users, groups = map[int64]bool{}, map[int64]bool{}
	for id := range d.users {
		users[id] = true
	}
	for id := range d.groups {
		groups[id] = true
	}
	return users, groups
}

// teamSpaceOf is a team space as Administration shows it.
func teamSpaceOf(ctx context.Context, q *store.Queries, row store.ListAllTeamSpacesRow, dir teamDirectory, d quota.Defaults) (teamSpaceJSON, error) {
	own := teamQuotaOf(row.QuotaBytes, false, row.QuotaAlertPercent, row.QuotaFullMode)
	// The space's own settings, as quota.SpaceSettings reads them (#274).
	settings := quota.Settings{Bytes: own.Bytes, AlertPercent: own.AlertPercent}
	if own.FullMode != nil {
		settings.Mode = quota.Mode(*own.FullMode)
	}
	out := teamSpaceJSON{
		ID: row.ID, Name: row.Name, CreatedAt: isoTime(row.CreatedAt), UsedBytes: row.UsedBytes,
		Quota: own, EffectiveQuota: toEffectiveQuotaJSON(quota.ForSpace(settings, d), row.UsedBytes),
		Access: []teamEntryJSON{},
	}
	if row.DeletedAt.Valid {
		del, purge := isoTime(row.DeletedAt.Int64), isoTime(teamSpacePurgeAt(row.DeletedAt.Int64))
		out.DeletedAt, out.PurgeAt = &del, &purge
	}
	entries, err := q.ListSpaceRootACL(ctx, row.ID)
	if err != nil {
		return out, err
	}
	for _, e := range entries {
		name := dir.users[e.PrincipalID]
		if e.PrincipalType == "group" {
			name = dir.groups[e.PrincipalID]
		}
		out.Access = append(out.Access, teamEntryJSON{
			Principal: teamPrincipalJSON{Kind: e.PrincipalType, ID: e.PrincipalID, Name: name}, Level: e.Level,
		})
	}
	return out, nil
}

// teamSpaces reads the team spaces as Administration shows them; only, when
// not zero, keeps that one.
func teamSpaces(ctx context.Context, q *store.Queries, only int64) ([]teamSpaceJSON, error) {
	rows, err := q.ListAllTeamSpaces(ctx)
	if err != nil {
		return nil, err
	}
	dir, err := readTeamDirectory(ctx, q)
	if err != nil {
		return nil, err
	}
	d, err := quota.LoadDefaults(ctx, q)
	if err != nil {
		return nil, err
	}
	out := []teamSpaceJSON{}
	for _, row := range rows {
		if only != 0 && row.ID != only {
			continue
		}
		j, err := teamSpaceOf(ctx, q, row, dir, d)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, nil
}

func teamSpaceOne(ctx context.Context, q *store.Queries, id int64) (teamSpaceJSON, error) {
	all, err := teamSpaces(ctx, q, id)
	if err != nil {
		return teamSpaceJSON{}, err
	}
	if len(all) == 0 {
		return teamSpaceJSON{}, errTeamSpaceNotFound
	}
	return all[0], nil
}

// liveTeamSpaceNames lists the team spaces in use, for the uniqueness rule.
func liveTeamSpaceNames(ctx context.Context, q *store.Queries) ([]teamNamed, error) {
	rows, err := q.ListAllTeamSpaces(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]teamNamed, 0, len(rows))
	for _, r := range rows {
		if !r.DeletedAt.Valid {
			out = append(out, teamNamed{ID: r.ID, Name: r.Name})
		}
	}
	return out, nil
}

// teamSpaceParam reads the team space of the URL, deleted or not; anything
// else (a personal or a mounted space) is 404.
func teamSpaceParam(ctx context.Context, q *store.Queries, r *http.Request) (store.Space, error) {
	id, ok := groupIDParam(r)
	if !ok {
		return store.Space{}, errTeamSpaceNotFound
	}
	sp, err := q.GetSpaceAny(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !isTeamSpace(sp)) {
		return store.Space{}, errTeamSpaceNotFound
	}
	return sp, err
}

func isTeamSpace(sp store.Space) bool {
	return sp.Type == "managed" && !sp.OwnerID.Valid
}

// saveTeamSpace writes a team space's name and root access in the caller's
// transaction (id 0: created).
func saveTeamSpace(ctx context.Context, q *store.Queries, id int64, req teamSpaceRequest, name string) (int64, error) {
	if req.Name != nil {
		live, err := liveTeamSpaceNames(ctx, q)
		if err != nil {
			return 0, err
		}
		if teamNameTaken(name, live, id) {
			return 0, &apiError{message: "This name is taken.", fields: map[string]string{"name": auth.FieldTaken}}
		}
	}
	if req.Access != nil {
		dir, err := readTeamDirectory(ctx, q)
		if err != nil {
			return 0, err
		}
		users, groups := dir.known()
		if !teamEntriesValid(*req.Access, users, groups) {
			return 0, &apiError{message: "Some fields are invalid.", fields: map[string]string{"access": auth.FieldInvalid}}
		}
	}
	switch {
	case id == 0:
		sp, err := q.CreateTeamSpace(ctx, name)
		if err != nil {
			return 0, err
		}
		id = sp.ID
		// Created while the version history records: followed from now on,
		// as a personal space (setup.go).
		if err := q.HistoryFollowNewSpace(ctx, store.HistoryFollowNewSpaceParams{SpaceID: id, FloorAt: time.Now().Unix()}); err != nil {
			return 0, err
		}
	case req.Name != nil:
		if _, err := q.RenameTeamSpace(ctx, store.RenameTeamSpaceParams{Name: name, ID: id}); err != nil {
			return 0, err
		}
	}
	if err := applySpaceQuota(ctx, q, id, req.Quota); err != nil {
		return 0, err
	}
	if req.Access != nil {
		if _, err := q.ClearSpaceRootACL(ctx, id); err != nil {
			return 0, err
		}
		for _, e := range *req.Access {
			if err := q.SetSpaceRootACL(ctx, store.SetSpaceRootACLParams{
				SpaceID: id, PrincipalType: e.Principal.Kind, PrincipalID: e.Principal.ID, Level: e.Level,
			}); err != nil {
				return 0, err
			}
		}
	}
	return id, nil
}

// checkTeamSpaceName judges the name of a request (sent or required).
func checkTeamSpaceName(req teamSpaceRequest, creating bool) (string, map[string]string) {
	fields := map[string]string{}
	name := ""
	switch {
	case req.Name != nil:
		var code string
		if name, code = teamNameCheck(*req.Name, false); code != "" {
			fields["name"] = code
		}
	case creating:
		fields["name"] = auth.FieldRequired
	}
	return name, fields
}

func (s *Server) listTeamSpaces(w http.ResponseWriter, r *http.Request) {
	out, err := teamSpaces(r.Context(), s.q, 0)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]teamSpaceJSON{"spaces": out})
}

func (s *Server) createTeamSpace(w http.ResponseWriter, r *http.Request) {
	var req teamSpaceRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	name, fields := checkTeamSpaceName(req, true)
	if len(fields) > 0 {
		writeValidation(w, "Some fields are invalid.", fields)
		return
	}
	if req.Access == nil {
		req.Access = &[]teamEntry{}
	}
	var out teamSpaceJSON
	err := s.withTx(r.Context(), func(q *store.Queries) error {
		id, err := saveTeamSpace(r.Context(), q, 0, req, name)
		if err != nil {
			return err
		}
		if err := s.auditSpaceSaved(r.Context(), q, r, spaceAudit{}, id); err != nil { // #277
			return err
		}
		out, err = teamSpaceOne(r.Context(), q, id)
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	s.forgetAllHomes(r.Context())
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) updateTeamSpace(w http.ResponseWriter, r *http.Request) {
	var req teamSpaceRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	name, fields := checkTeamSpaceName(req, false)
	if len(fields) > 0 {
		writeValidation(w, "Some fields are invalid.", fields)
		return
	}
	var out teamSpaceJSON
	err := s.withTx(r.Context(), func(q *store.Queries) error {
		sp, err := teamSpaceParam(r.Context(), q, r)
		if err != nil {
			return err
		}
		// A deleted space is restored first, then changed.
		if sp.DeletedAt.Valid {
			return errTeamSpaceNotFound
		}
		before, err := readSpaceAudit(r.Context(), q, sp.ID) // #277
		if err != nil {
			return err
		}
		if _, err := saveTeamSpace(r.Context(), q, sp.ID, req, name); err != nil {
			return err
		}
		if err := s.auditSpaceSaved(r.Context(), q, r, before, sp.ID); err != nil { // #277
			return err
		}
		out, err = teamSpaceOne(r.Context(), q, sp.ID)
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	s.forgetAllHomes(r.Context())
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) deleteTeamSpace(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ConfirmName string `json:"confirmName"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	err := s.withTx(r.Context(), func(q *store.Queries) error {
		sp, err := teamSpaceParam(r.Context(), q, r)
		if err != nil {
			return err
		}
		if sp.DeletedAt.Valid {
			return errTeamSpaceNotFound
		}
		if !teamConfirmMatches(req.ConfirmName, sp.Name) {
			return errSpaceConfirm
		}
		if err := s.auditSpace(r.Context(), q, r, audit.SpaceDelete, sp); err != nil { // #277
			return err
		}
		_, err = q.SetTeamSpaceDeleted(r.Context(), store.SetTeamSpaceDeletedParams{
			DeletedAt: sql.NullInt64{Int64: s.now().Unix(), Valid: true}, ID: sp.ID,
		})
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	s.forgetAllHomes(r.Context())
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) restoreTeamSpace(w http.ResponseWriter, r *http.Request) {
	var out teamSpaceJSON
	err := s.withTx(r.Context(), func(q *store.Queries) error {
		sp, err := teamSpaceParam(r.Context(), q, r)
		if err != nil {
			return err
		}
		if !sp.DeletedAt.Valid || !teamSpaceRestorable(sp.DeletedAt.Int64, s.now()) {
			return errTeamSpaceNotFound
		}
		live, err := liveTeamSpaceNames(r.Context(), q)
		if err != nil {
			return err
		}
		if teamNameTaken(sp.Name, live, sp.ID) {
			return errSpaceNameTaken
		}
		if _, err := q.SetTeamSpaceDeleted(r.Context(), store.SetTeamSpaceDeletedParams{ID: sp.ID}); err != nil {
			return err
		}
		if err := s.auditSpace(r.Context(), q, r, audit.SpaceRestore, sp); err != nil { // #277
			return err
		}
		out, err = teamSpaceOne(r.Context(), q, sp.ID)
		return err
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	s.forgetAllHomes(r.Context())
	writeJSON(w, http.StatusOK, out)
}

// forgetAllHomes drops the kept answers of GET /home of everyone: a team
// space came, went or changed.
func (s *Server) forgetAllHomes(ctx context.Context) {
	users, err := s.q.ListUsers(context.WithoutCancel(ctx))
	if err != nil {
		return
	}
	for _, u := range users {
		s.homeMemo.forget(u.ID)
	}
}

// purgeDeletedTeamSpaces deletes for good the team spaces deleted more than
// 30 days ago, as the trash does: their files and old versions with their
// blobs, then the row (nodes, entries and rules go with it). It runs with
// the hourly trash purge.
func (s *Server) purgeDeletedTeamSpaces(ctx context.Context) {
	before := s.now().Add(-teamSpaceRetention).Unix()
	ids, err := s.q.ListPurgeableTeamSpaces(ctx, sql.NullInt64{Int64: before, Valid: true})
	if err != nil {
		if ctx.Err() == nil {
			s.logger.Error("purge the deleted team spaces", "error", err.Error())
		}
		return
	}
	for _, id := range ids {
		if err := s.purgeTeamSpace(ctx, id); err != nil {
			if ctx.Err() != nil {
				return
			}
			s.logger.Error("purge a deleted team space", "space", id, "error", err.Error())
			continue
		}
		s.logger.Info("purged a deleted team space", "space", id)
	}
}

// teamSpacePurgeable tells whether a space read again is still a deleted
// team space past its 30 days: a space restored meanwhile is never purged,
// even when the clock went back (#272).
func (s *Server) teamSpacePurgeable(sp store.Space) bool {
	return isTeamSpace(sp) && sp.DeletedAt.Valid && !teamSpaceRestorable(sp.DeletedAt.Int64, s.now())
}

// deleteSpaceOutsideRefs deletes the rows that name a node of the space in
// tables without a foreign key to nodes (#272).
func deleteSpaceOutsideRefs(ctx context.Context, q *store.Queries, id int64) error {
	if err := q.DeleteSpaceShareLinks(ctx, id); err != nil {
		return err
	}
	if err := q.DeleteSpaceAddonSaves(ctx, id); err != nil {
		return err
	}
	return q.DeleteSpaceTasks(ctx, id)
}

func (s *Server) purgeTeamSpace(ctx context.Context, id int64) error {
	// What points into the space from outside goes first, while its nodes
	// are all there: public links, addon saves and tasks (#272).
	err := s.withTx(ctx, func(q *store.Queries) error {
		sp, err := q.GetSpaceAny(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !s.teamSpacePurgeable(sp) {
			return nil
		}
		return deleteSpaceOutsideRefs(ctx, q, id)
	})
	if err != nil {
		return err
	}
	// A big space goes then in short transactions (as an account's), each
	// reading the space again.
	keys, err := s.shrinkSpaceWhile(ctx, id, s.teamSpacePurgeable)
	if err != nil {
		s.deleteQueuedBlobs(ctx, keys)
		return err
	}
	gone := false
	err = s.withTx(ctx, func(q *store.Queries) error {
		sp, err := q.GetSpaceAny(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// Restored meanwhile: it stays.
		if !s.teamSpacePurgeable(sp) {
			return nil
		}
		left, err := q.SpaceBlobKeys(ctx, id)
		if err != nil {
			return err
		}
		thumbs, err := q.SpaceThumbKeys(ctx, id)
		if err != nil {
			return err
		}
		left = append(left, thumbs...)
		if err := queueBlobDeletes(ctx, q, left, s.now()); err != nil {
			return err
		}
		keys = append(keys, left...)
		if err := q.HistoryDeleteSpace(ctx, id); err != nil {
			return err
		}
		// The feed keeps its "delete" changes: an addon that follows it
		// learns the files are gone; the daily purge of the feed ends them.
		if err := q.DeleteSpaceNodeChanges(ctx, id); err != nil {
			return err
		}
		if err := s.auditSpace(ctx, q, nil, audit.SpacePurge, sp); err != nil { // #277
			return err
		}
		_, err = q.DeleteDeletedTeamSpace(ctx, id)
		gone = err == nil
		return err
	})
	s.deleteQueuedBlobs(ctx, keys)
	if err != nil || !gone {
		return err
	}
	// Its history lines; a failure leaves them to the hourly history purge.
	if err := history.DeleteSpaceLines(ctx, s.q, id); err != nil {
		s.logger.Warn("delete the history lines of a purged team space", "space", id, "error", err.Error())
	}
	return nil
}
