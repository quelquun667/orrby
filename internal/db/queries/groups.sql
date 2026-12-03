-- Groups, their members and their quotas (migrations 00001 and 00032; the
-- groups issue #272, the quotas issue #274). Dates are Unix seconds.
-- groups.id is not AUTOINCREMENT: a deleted group's id can be given again,
-- and the triggers of 00032 make sure the new group inherits nothing.

-- ListGroups gives every group with its number of members, by name.
-- name: ListGroups :many
SELECT g.*, CAST((SELECT count(*) FROM group_members gm WHERE gm.group_id = g.id) AS INTEGER) AS member_count
FROM groups g
ORDER BY g.name, g.id;

-- name: GetGroup :one
SELECT * FROM groups WHERE id = ?;

-- name: GetGroupByName :one
SELECT * FROM groups WHERE name = ?;

-- CreateGroup makes a local group (a directory group comes with v0.7).
-- Never INSERT OR REPLACE INTO groups: REPLACE deletes and inserts the row
-- again, and the trigger groups_insert_forget_old_id then drops the access
-- and the link settings of a group that still exists. A synchronisation
-- (v0.7) writes INSERT ... ON CONFLICT (id) DO UPDATE instead.
-- name: CreateGroup :one
INSERT INTO groups (name) VALUES (@name) RETURNING *;

-- name: RenameGroup :execrows
UPDATE groups SET name = @name WHERE id = @id AND source = 'local';

-- DeleteGroup takes its members (foreign key), its access entries and its
-- "Create links" setting (triggers), and its file type rules (foreign key).
-- name: DeleteGroup :execrows
DELETE FROM groups WHERE id = ?;

-- SetGroupQuota sets the default quota of the group's members. quota_bytes
-- NULL: no default from this group; quota_unlimited 1 (with a NULL
-- quota_bytes): no limit; alert and mode NULL: the server's.
-- name: SetGroupQuota :execrows
UPDATE groups SET quota_bytes = sqlc.narg('quota_bytes'), quota_unlimited = @quota_unlimited,
    quota_alert_percent = sqlc.narg('quota_alert_percent'), quota_full_mode = sqlc.narg('quota_full_mode')
WHERE id = @id;

-- ListGroupMembers gives the accounts of a group, by username.
-- name: ListGroupMembers :many
SELECT u.id, u.username, u.is_admin, u.disabled, u.source
FROM group_members gm JOIN users u ON u.id = gm.user_id
WHERE gm.group_id = ?
ORDER BY u.username;

-- AddGroupMember does nothing when the person is already a member.
-- name: AddGroupMember :exec
INSERT INTO group_members (group_id, user_id) VALUES (@group_id, @user_id)
ON CONFLICT (group_id, user_id) DO NOTHING;

-- name: RemoveGroupMember :execrows
DELETE FROM group_members WHERE group_id = @group_id AND user_id = @user_id;

-- ListGroupsOfUser gives the groups of an account with their quota settings,
-- for the quota decision and the "Effective access" of a person.
-- name: ListGroupsOfUser :many
SELECT g.* FROM groups g JOIN group_members gm ON gm.group_id = g.id
WHERE gm.user_id = ?
ORDER BY g.name, g.id;

-- ListGroupMemberships gives every (group, account) pair, for pages that
-- show the groups of many people at once (Administration > Users).
-- name: ListGroupMemberships :many
SELECT group_id, user_id FROM group_members ORDER BY user_id, group_id;

-- ListLocalGroupIDsOfUser gives the ids of the local groups of an account
-- (the Users page saves them as a whole list, #272).
-- name: ListLocalGroupIDsOfUser :many
SELECT g.id FROM groups g JOIN group_members gm ON gm.group_id = g.id
WHERE gm.user_id = ? AND g.source = 'local'
ORDER BY g.id;
