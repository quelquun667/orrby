-- Who may use each component that serves people (#78): no row in
-- addon_access is everyone; a row lets in only its entries (none: nobody).

-- name: GetAddonAccessRule :one
SELECT updated_at FROM addon_access WHERE addon_id = ?;

-- name: ListAddonAccessEntries :many
SELECT principal_type, principal_id FROM addon_access_entries
WHERE addon_id = ?
ORDER BY principal_type, principal_id;

-- One line per entry, and one line with no entry (NULL type and id) for a
-- rule that lets nobody in.
-- name: ListAddonAccessRules :many
SELECT a.addon_id, e.principal_type, e.principal_id
FROM addon_access a
LEFT JOIN addon_access_entries e ON e.addon_id = a.addon_id
ORDER BY a.addon_id, e.principal_type, e.principal_id;

-- name: PutAddonAccessRule :exec
INSERT INTO addon_access (addon_id, updated_at) VALUES (?, ?)
ON CONFLICT (addon_id) DO UPDATE SET updated_at = excluded.updated_at;

-- name: DeleteAddonAccessRule :exec
DELETE FROM addon_access WHERE addon_id = ?;

-- name: DeleteAddonAccessEntries :exec
DELETE FROM addon_access_entries WHERE addon_id = ?;

-- name: InsertAddonAccessEntry :exec
INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES (?, ?, ?);

-- The distinct enabled accounts listed in user_ids or members of a group of
-- group_ids.
-- name: CountAddonAccessPeople :one
SELECT count(*) FROM users u
WHERE u.disabled = 0 AND (
    u.id IN (sqlc.slice('user_ids'))
    OR u.id IN (SELECT gm.user_id FROM group_members gm WHERE gm.group_id IN (sqlc.slice('group_ids')))
);

-- The accounts and the groups named by a rule, for PUT (#78, "Cost"): what
-- it checks and names, never every account under its write lock.
-- name: ListAddonAccessUsers :many
SELECT id, username, disabled FROM users WHERE id IN (sqlc.slice('ids'));

-- name: ListAddonAccessGroups :many
SELECT id, name, source, directory_missing_since, directory_kind FROM groups WHERE id IN (sqlc.slice('ids'));

-- name: CountEnabledUsers :one
SELECT count(*) FROM users WHERE disabled = 0;
