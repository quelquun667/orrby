package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
)

// The groups of a person on the Users page (#272). This file belongs to
// #272 alone: updateUser and the user's JSON call these hooks, wired once
// by #271, so that #272, #274 and #275 never edit the same lines.

// applyUserGroups saves the `groupIds` of PATCH /admin/users/{id}, in the
// transaction of the change (raw is null when the field is absent): the
// whole list of the person's local groups. A group that does not exist, or
// a group of the directory (its members come from there), is refused.
func applyUserGroups(ctx context.Context, q *store.Queries, target store.User, raw json.RawMessage) error {
	if !fieldSent(raw) {
		return nil
	}
	invalid := &apiError{message: "Some fields are invalid.", fields: map[string]string{"groupIds": auth.FieldInvalid}}
	var wanted []int64
	if err := json.Unmarshal(raw, &wanted); err != nil {
		return invalid
	}
	local := map[int64]bool{}
	for _, id := range wanted {
		g, err := q.GetGroup(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return invalid
		}
		if err != nil {
			return err
		}
		local[g.ID] = g.Source == "local"
	}
	if !teamIDsKnown(wanted, local) {
		return invalid
	}
	current, err := q.ListLocalGroupIDsOfUser(ctx, target.ID)
	if err != nil {
		return err
	}
	add, remove := teamMemberDiff(current, wanted)
	for _, id := range add {
		if err := q.AddGroupMember(ctx, store.AddGroupMemberParams{GroupID: id, UserID: target.ID}); err != nil {
			return err
		}
	}
	for _, id := range remove {
		if _, err := q.RemoveGroupMember(ctx, store.RemoveGroupMemberParams{GroupID: id, UserID: target.ID}); err != nil {
			return err
		}
	}
	return nil
}

// fillUserGroups sets the person's `groupIds` in their JSON (every group,
// local or of the directory), for the administration only (admin is false
// on GET /auth/me).
func fillUserGroups(ctx context.Context, q *store.Queries, u store.User, j *userJSON, admin bool) error {
	if !admin {
		return nil
	}
	groups, err := q.ListGroupsOfUser(ctx, u.ID)
	if err != nil {
		return err
	}
	ids := make([]int64, 0, len(groups))
	for _, g := range groups {
		ids = append(ids, g.ID)
	}
	j.GroupIDs = ids
	return nil
}
