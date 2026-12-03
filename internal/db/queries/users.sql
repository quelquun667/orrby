-- name: CreateUser :one
INSERT INTO users (username, password_hash, is_admin, source, external_id, quota_bytes)
VALUES (?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetUserByID :one
SELECT * FROM users WHERE id = ?;

-- GetUserByUsername ignores case: the username column is COLLATE NOCASE.
-- name: GetUserByUsername :one
SELECT * FROM users WHERE username = ?;

-- name: ListUsers :many
SELECT * FROM users ORDER BY username;

-- name: CountUsers :one
SELECT count(*) FROM users;

-- name: SetUserDisabled :execrows
UPDATE users SET disabled = ? WHERE id = ?;

-- name: SetUserAdmin :execrows
UPDATE users SET is_admin = ? WHERE id = ?;

-- name: SetUserPasswordHash :execrows
UPDATE users SET password_hash = ? WHERE id = ?;

-- name: SetUserLastLogin :exec
UPDATE users SET last_login_at = ? WHERE id = ?;

-- name: DeleteUser :execrows
DELETE FROM users WHERE id = ?;

-- name: CountEnabledAdmins :one
SELECT count(*) FROM users WHERE is_admin = 1 AND disabled = 0;

-- UsedBytes is the size of the files in the user's personal space, trash
-- included: trashed files still take disk space until the trash is emptied,
-- so they count toward the quota too.
-- The objects the addons keep for the user count too (addon_blobs: a file
-- sent between devices, while it waits).
-- name: UsedBytes :one
SELECT CAST(
    coalesce((SELECT sum(n.size) FROM nodes n JOIN spaces s ON s.id = n.space_id
              WHERE s.owner_id = sqlc.arg(owner_id)), 0)
    + coalesce((SELECT sum(b.size) FROM addon_blobs b WHERE b.owner_id = sqlc.arg(owner_id)), 0)
AS INTEGER) AS used_bytes;

-- ListUsedBytes is UsedBytes for every user who has nodes.
-- name: ListUsedBytes :many
SELECT CAST(u.owner_id AS INTEGER) AS user_id, CAST(coalesce(sum(u.size), 0) AS INTEGER) AS used_bytes
FROM (
    SELECT s.owner_id AS owner_id, n.size AS size
    FROM nodes n JOIN spaces s ON s.id = n.space_id
    WHERE s.owner_id IS NOT NULL
    UNION ALL
    SELECT b.owner_id AS owner_id, b.size AS size FROM addon_blobs b
) u
GROUP BY u.owner_id;

-- name: ListUserGroupIDs :many
SELECT group_id FROM group_members WHERE user_id = ? ORDER BY group_id;
