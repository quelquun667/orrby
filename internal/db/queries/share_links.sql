-- Share links and drop links (migration 00030, internal/api/sharelinks.go).
-- Dates are Unix seconds.

-- name: InsertShareLink :one
INSERT INTO share_links (kind, token_hash, node_id, created_by, created_at, expires_at,
    password_hash, max_downloads, max_files, max_file_bytes)
VALUES (@kind, @token_hash, @node_id, @created_by, @created_at, sqlc.narg('expires_at'),
    sqlc.narg('password_hash'), sqlc.narg('max_downloads'), sqlc.narg('max_files'), sqlc.narg('max_file_bytes'))
RETURNING *;

-- name: GetShareLink :one
SELECT * FROM share_links WHERE id = ?;

-- name: GetShareLinkByTokenHash :one
SELECT * FROM share_links WHERE token_hash = ?;

-- ListShareLinksOf is a page of one account's links, newest first: kind and
-- node_id filter when not empty; before is the cursor (the last id of the
-- previous page, 0 for the first).
-- name: ListShareLinksOf :many
SELECT * FROM share_links
WHERE created_by = @created_by
    AND (CAST(@kind AS TEXT) = '' OR kind = @kind)
    AND (CAST(@node_id AS TEXT) = '' OR node_id = @node_id)
    AND (CAST(@before AS INTEGER) = 0 OR id < @before)
ORDER BY id DESC
LIMIT @lim;

-- ListAllShareLinks is ListShareLinksOf for every account (Administration).
-- name: ListAllShareLinks :many
SELECT * FROM share_links
WHERE (CAST(@kind AS TEXT) = '' OR kind = @kind)
    AND (CAST(@before AS INTEGER) = 0 OR id < @before)
ORDER BY id DESC
LIMIT @lim;

-- name: UpdateShareLinkOptions :exec
UPDATE share_links
SET expires_at = sqlc.narg('expires_at'), password_hash = sqlc.narg('password_hash'),
    max_downloads = sqlc.narg('max_downloads'), max_files = sqlc.narg('max_files'),
    max_file_bytes = sqlc.narg('max_file_bytes')
WHERE id = @id;

-- DisableShareLink disables a link for good; a disabled one keeps its date.
-- name: DisableShareLink :execrows
UPDATE share_links SET disabled_at = coalesce(disabled_at, @now) WHERE id = @id;

-- CountShareDownload counts one download, unless the limit is reached: one
-- statement, so two downloads at the same moment never pass the limit.
-- name: CountShareDownload :execrows
UPDATE share_links SET downloads = downloads + 1
WHERE id = @id AND disabled_at IS NULL AND (max_downloads IS NULL OR downloads < max_downloads);

-- SharedAmong returns the links of user to the nodes among ids that no stored
-- reason stops (disabled, expired, limit reached): the explorer's mark. The
-- creator's rights and the item's state are the caller's own check.
-- name: SharedAmong :many
SELECT * FROM share_links
WHERE created_by = sqlc.arg(user_id) AND disabled_at IS NULL
    AND (expires_at IS NULL OR expires_at > sqlc.arg(now))
    AND (max_downloads IS NULL OR downloads < max_downloads)
    AND (max_files IS NULL OR files_received < max_files)
    AND node_id IN (sqlc.slice(ids))
ORDER BY id;

-- name: GetLinkPermission :one
SELECT setting FROM link_permissions WHERE principal_kind = @principal_kind AND principal_id = @principal_id;

-- name: SetLinkPermission :exec
INSERT INTO link_permissions (principal_kind, principal_id, setting) VALUES (@principal_kind, @principal_id, @setting)
ON CONFLICT (principal_kind, principal_id) DO UPDATE SET setting = excluded.setting;

-- name: DeleteLinkPermission :exec
DELETE FROM link_permissions WHERE principal_kind = @principal_kind AND principal_id = @principal_id;

-- name: ListUserLinkPermissions :many
SELECT principal_id, setting FROM link_permissions WHERE principal_kind = 'user';

-- GroupLinkPermissionsOf returns the settings of the groups user is in.
-- name: GroupLinkPermissionsOf :many
SELECT lp.setting FROM link_permissions AS lp
JOIN group_members AS gm ON lp.principal_kind = 'group' AND lp.principal_id = gm.group_id
WHERE gm.user_id = ?;

-- DeleteLinkSecretsMadeBy forgets the tokens (secrets "link.<id>") of the
-- links an account made, for its deletion; the rows themselves stay.
-- name: DeleteLinkSecretsMadeBy :execrows
DELETE FROM secrets WHERE name IN (SELECT 'link.' || id FROM share_links WHERE created_by = ?);

-- CountDropReceived counts one file a drop link received, unless the link is
-- disabled or its limit of files is reached: one statement, in the
-- transaction that creates the node, so two finishes at the same moment
-- never pass the limit.
-- name: CountDropReceived :execrows
UPDATE share_links SET files_received = files_received + 1, last_received_at = @now
WHERE id = @id AND kind = 'drop' AND disabled_at IS NULL
    AND (max_files IS NULL OR files_received < max_files);

-- name: InsertLinkReceived :exec
INSERT INTO link_received (link_id, upload_id, node_id, uploader_name, size, received_at)
VALUES (@link_id, @upload_id, @node_id, sqlc.narg('uploader_name'), @size, @received_at);

-- name: GetLinkReceivedByUpload :one
SELECT * FROM link_received WHERE upload_id = ?;

-- ListLinkReceived is a page of the files a link received, newest first;
-- before is the cursor (the last id of the previous page, 0 for the first).
-- name: ListLinkReceived :many
SELECT * FROM link_received
WHERE link_id = @link_id AND (CAST(@before AS INTEGER) = 0 OR id < @before)
ORDER BY id DESC
LIMIT @lim;
