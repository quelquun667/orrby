-- The directory and SSO identity layer (#303, internal/directory).

-- name: ListSyncAccounts :many
SELECT id, username, source, external_id, is_admin, disabled, disabled_by,
       directory_missing_since, password_hash, directory_kind
FROM users ORDER BY id;

-- name: CreateDirectoryUser :one
INSERT INTO users (username, is_admin, source, external_id, display_name, email, directory_sid, directory_seen_at, directory_kind)
VALUES (?, ?, 'ldap', ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateDirectoryUser :execrows
UPDATE users SET username = ?, is_admin = ?, display_name = ?, email = ?, directory_sid = ?,
       directory_seen_at = ?, directory_missing_since = NULL
WHERE id = ? AND source = 'ldap' AND directory_kind = ?;

-- name: MarkDirectoryMissing :execrows
UPDATE users SET directory_missing_since = coalesce(directory_missing_since, ?)
WHERE id = ? AND source = 'ldap' AND directory_kind = ?;

-- name: SetUserDisabledBy :execrows
UPDATE users SET disabled = ?, disabled_by = ? WHERE id = ?;

-- name: CountRescueAdmins :one
SELECT count(*) FROM users
WHERE source = 'local' AND is_admin = 1 AND disabled = 0 AND password_hash IS NOT NULL;

-- name: UpsertDirectoryConflict :exec
INSERT INTO directory_conflicts (kind, source, external_id, wanted_name, local_id, found_at, directory_kind, guest, origin)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (kind, source, external_id) DO UPDATE
SET wanted_name = excluded.wanted_name, local_id = excluded.local_id,
    directory_kind = excluded.directory_kind, guest = excluded.guest, origin = excluded.origin;

-- name: ListDirectoryConflicts :many
SELECT * FROM directory_conflicts ORDER BY found_at, id;

-- name: GetDirectoryConflict :one
SELECT * FROM directory_conflicts WHERE id = ?;

-- name: IgnoreDirectoryConflict :execrows
UPDATE directory_conflicts SET ignored_at = ? WHERE id = ? AND ignored_at IS NULL;

-- name: DeleteDirectoryConflict :execrows
DELETE FROM directory_conflicts WHERE id = ?;

-- name: DeleteResolvedConflicts :exec
DELETE FROM directory_conflicts WHERE kind = 'user' AND source = ? AND external_id = ? AND directory_kind = ?;

-- name: LinkLocalUser :execrows
UPDATE users SET source = ?, directory_kind = ?, external_id = ?, password_hash = NULL, disabled_by = NULL
WHERE id = ? AND source IN ('local', 'oidc');

-- name: RenameUser :execrows
UPDATE users SET username = ? WHERE id = ?;

-- name: GetUserByIdentity :one
SELECT u.* FROM users u JOIN user_identities i ON i.user_id = u.id
WHERE i.issuer = ? AND i.subject = ?;

-- name: CreateUserIdentity :exec
INSERT INTO user_identities (user_id, issuer, subject, created_at, name) VALUES (?, ?, ?, ?, ?);

-- name: GetUserIdentityOfIssuer :one
SELECT * FROM user_identities WHERE user_id = ? AND issuer = ? ORDER BY id LIMIT 1;

-- name: DeleteUserIdentitiesOfIssuer :execrows
DELETE FROM user_identities WHERE user_id = ? AND issuer = ?;

-- name: DeleteUserIdentities :execrows
DELETE FROM user_identities WHERE user_id = ?;

-- name: TouchUserIdentity :exec
UPDATE user_identities SET last_used_at = ? WHERE issuer = ? AND subject = ?;

-- name: CreateSSOUser :one
INSERT INTO users (username, is_admin, source, external_id, display_name, email)
VALUES (?, 0, 'oidc', ?, ?, ?)
RETURNING *;

-- name: SetMustChangePassword :execrows
UPDATE users SET password_hash = ?, must_change_password = ?, password_changed_at = ? WHERE id = ?;

-- name: ResolveUserSIDs :many
SELECT id, username, directory_sid, disabled, directory_missing_since FROM users WHERE directory_sid IN (sqlc.slice('sids'));

-- name: ResolveGroupSIDs :many
SELECT id, name, directory_sid, directory_missing_since FROM groups WHERE directory_sid IN (sqlc.slice('sids'));

-- name: GetDirectoryUserByExternalID :one
SELECT * FROM users WHERE source = ? AND external_id = ?;

-- name: ClearMustChangePassword :exec
UPDATE users SET must_change_password = 0 WHERE id = ?;

-- name: LinkLocalGroup :execrows
UPDATE groups SET source = 'ldap', directory_kind = ?, external_id = ? WHERE id = ? AND source = 'local';

-- name: GetDirectoryUserOfKind :one
SELECT * FROM users WHERE source = 'ldap' AND directory_kind = ? AND external_id = ?;

-- name: RenameGroupAny :execrows
UPDATE groups SET name = ? WHERE id = ?;
