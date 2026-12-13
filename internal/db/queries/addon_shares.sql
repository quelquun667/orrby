-- name: ListAddonShares :many
-- The entries of one object, with the name of each principal ('' when the
-- principal is gone: left out by the caller, never shown as an empty name).
SELECT s.principal_type, s.principal_id, s.level, s.owner_id,
       CAST(coalesce(CASE s.principal_type WHEN 'user' THEN u.username ELSE g.name END, '') AS TEXT) AS name,
       coalesce(u.disabled, 0) AS disabled,
       g.directory_missing_since AS directory_missing_since
FROM addon_shares s
LEFT JOIN users u ON s.principal_type = 'user' AND u.id = s.principal_id
LEFT JOIN groups g ON s.principal_type = 'group' AND g.id = s.principal_id
WHERE s.addon_id = sqlc.arg(addon_id) AND s.object_id = sqlc.arg(object_id)
ORDER BY s.principal_type, name, s.principal_id;

-- name: GetAddonShareOwner :one
SELECT owner_id FROM addon_shares WHERE addon_id = ? AND object_id = ? LIMIT 1;

-- name: DeleteAddonShares :execrows
DELETE FROM addon_shares WHERE addon_id = ? AND object_id = ?;

-- name: InsertAddonShare :exec
INSERT INTO addon_shares (addon_id, object_id, owner_id, principal_type, principal_id, level, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: DeleteAddonSharesOfAddon :execrows
DELETE FROM addon_shares WHERE addon_id = ?;

-- name: SharedWithUser :many
-- The objects of addon_id shared with user_id, directly or through one of
-- its groups, the highest level winning; never the user's own.
SELECT object_id, owner_id,
       CAST(max(CASE level WHEN 'edit' THEN 2 ELSE 1 END) AS INTEGER) AS share_rank
FROM addon_shares
WHERE addon_id = sqlc.arg(addon_id) AND owner_id <> sqlc.arg(user_id)
  AND ((principal_type = 'user' AND principal_id = sqlc.arg(user_id))
    OR (principal_type = 'group' AND principal_id IN
        (SELECT group_id FROM group_members WHERE user_id = sqlc.arg(user_id))))
GROUP BY object_id, owner_id
ORDER BY object_id
LIMIT 1000;

-- name: CountAddonSharePeople :one
-- The distinct enabled accounts an object reaches, owner left out.
SELECT count(*) FROM users u
WHERE u.disabled = 0 AND u.id <> sqlc.arg(owner_id) AND (
    u.id IN (SELECT a.principal_id FROM addon_shares a
             WHERE a.addon_id = sqlc.arg(addon_id) AND a.object_id = sqlc.arg(object_id) AND a.principal_type = 'user')
 OR u.id IN (SELECT m.user_id FROM group_members m JOIN addon_shares s
             ON s.principal_type = 'group' AND s.principal_id = m.group_id
             WHERE s.addon_id = sqlc.arg(addon_id) AND s.object_id = sqlc.arg(object_id)));

-- name: CountSharesOfOwner :one
-- [Q2] For the warning before deleting an account: the objects it shares
-- and the distinct enabled accounts they reach, the owner left out.
SELECT
  (SELECT count(*) FROM (SELECT DISTINCT o.addon_id, o.object_id FROM addon_shares o WHERE o.owner_id = sqlc.arg(owner_id))) AS objects,
  (SELECT count(*) FROM users u WHERE u.disabled = 0 AND u.id <> sqlc.arg(owner_id) AND (
      u.id IN (SELECT a.principal_id FROM addon_shares a WHERE a.owner_id = sqlc.arg(owner_id) AND a.principal_type = 'user')
   OR u.id IN (SELECT m.user_id FROM group_members m JOIN addon_shares s
               ON s.principal_type = 'group' AND s.principal_id = m.group_id
               WHERE s.owner_id = sqlc.arg(owner_id)))) AS people;
