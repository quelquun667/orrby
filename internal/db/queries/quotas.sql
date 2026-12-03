-- Quotas of people and team spaces (migration 00032, the quotas issue
-- #274); the groups' are in groups.sql. A file of a team space (managed,
-- no owner) counts in the space's quota, never in the uploader's (owner's
-- decision, 2026-11-25).

-- name: GetUserQuota :one
SELECT id, quota_bytes, quota_unlimited, quota_alert_percent, quota_full_mode
FROM users WHERE id = ?;

-- SetUserQuota sets an account's own quota. quota_bytes NULL and
-- quota_unlimited 0: the groups' default, then the server's; quota_unlimited
-- 1 (with a NULL quota_bytes): no limit; alert and mode NULL: inherited.
-- name: SetUserQuota :execrows
UPDATE users SET quota_bytes = sqlc.narg('quota_bytes'), quota_unlimited = @quota_unlimited,
    quota_alert_percent = sqlc.narg('quota_alert_percent'), quota_full_mode = sqlc.narg('quota_full_mode')
WHERE id = @id;

-- ListTeamSpaces gives the managed spaces without an owner, by name; a
-- deleted space (deleted_at set) is left out.
-- name: ListTeamSpaces :many
SELECT * FROM spaces WHERE type = 'managed' AND owner_id IS NULL AND deleted_at IS NULL ORDER BY name, id;

-- name: GetSpaceQuota :one
SELECT id, quota_bytes, quota_alert_percent, quota_full_mode FROM spaces WHERE id = ?;

-- SetSpaceQuota sets a team space's quota; it changes nothing (0 rows) on a
-- personal, a mounted or a deleted space. quota_bytes NULL: no quota.
-- name: SetSpaceQuota :execrows
UPDATE spaces SET quota_bytes = sqlc.narg('quota_bytes'),
    quota_alert_percent = sqlc.narg('quota_alert_percent'), quota_full_mode = sqlc.narg('quota_full_mode')
WHERE id = @id AND type = 'managed' AND owner_id IS NULL AND deleted_at IS NULL;

-- ListTeamSpaceUsedBytes is SpaceUsedBytes (files.sql) for every team space
-- not deleted.
-- name: ListTeamSpaceUsedBytes :many
SELECT s.id AS space_id, CAST(coalesce(sum(n.size), 0) AS INTEGER) AS used_bytes
FROM spaces s LEFT JOIN nodes n ON n.space_id = s.id
WHERE s.type = 'managed' AND s.owner_id IS NULL AND s.deleted_at IS NULL
GROUP BY s.id;
