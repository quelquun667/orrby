-- ListRecentFiles returns live files of a space, newest first (see the
-- nodes_recent index), after the cursor (before_at, before_id): pass the
-- recent_at and id of the last row of the page before, or the largest
-- integer and '' for the first page. The expression must stay the one of
-- the index for SQLite to use it.
-- name: ListRecentFiles :many
SELECT sqlc.embed(nodes), CAST(coalesce(mtime, updated_at) AS INTEGER) AS recent_at
FROM nodes
WHERE space_id = sqlc.arg(space_id) AND is_dir = 0 AND deleted_at IS NULL
    AND (coalesce(mtime, updated_at) < sqlc.arg(before_at)
         OR (coalesce(mtime, updated_at) = sqlc.arg(before_at) AND id < sqlc.arg(before_id)))
ORDER BY coalesce(mtime, updated_at) DESC, id DESC
LIMIT sqlc.arg(page_size);

-- SpaceUsageByType sums the files of a space by media type, the trash apart.
-- name: SpaceUsageByType :many
SELECT mime, CAST(deleted_at IS NOT NULL AS INTEGER) AS trashed,
    CAST(coalesce(sum(size), 0) AS INTEGER) AS bytes, CAST(count(*) AS INTEGER) AS files
FROM nodes
WHERE space_id = sqlc.arg(space_id) AND is_dir = 0
GROUP BY mime, deleted_at IS NOT NULL;

-- ListNodesByID returns the nodes of a batch of ids, those that exist, in
-- no particular order: the folders of a page of recent files, read at once.
-- name: ListNodesByID :many
SELECT * FROM nodes WHERE id IN (sqlc.slice(ids));
