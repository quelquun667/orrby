-- Links between an addon's objects and files or folders (node_links, #123).
-- Who may see a link is decided in Go (internal/access/links.go); these
-- queries only read and write the rows.

-- name: InsertNodeLink :exec
INSERT INTO node_links (addon_id, object_id, node_id, space_id, created_by, created_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (addon_id, object_id, node_id) DO NOTHING;

-- LiveLinksOfObject counts the links of an object to nodes that still
-- exist (witnesses left out), and how many of them go to node_id (linking
-- it again is a no-op): LinkNode bounds the first.
-- name: LiveLinksOfObject :one
SELECT count(*) AS live,
       CAST(COALESCE(SUM(node_id = sqlc.arg(node_id)), 0) AS INTEGER) AS to_node
FROM node_links
WHERE addon_id = sqlc.arg(addon_id) AND object_id = sqlc.arg(object_id) AND node_id IS NOT NULL;

-- name: DeleteNodeLink :execrows
DELETE FROM node_links
WHERE id = sqlc.arg(id) AND addon_id = sqlc.arg(addon_id) AND object_id = sqlc.arg(object_id);

-- name: DeleteObjectLinks :execrows
DELETE FROM node_links WHERE addon_id = sqlc.arg(addon_id) AND object_id = sqlc.arg(object_id);

-- LinksOfObject returns the links of one object, oldest first; node_id is
-- NULL for a node deleted for good.
-- name: LinksOfObject :many
SELECT id, node_id, created_by FROM node_links
WHERE addon_id = sqlc.arg(addon_id) AND object_id = sqlc.arg(object_id)
ORDER BY id;

-- name: ObjectsOfNode :many
SELECT object_id FROM node_links
WHERE addon_id = sqlc.arg(addon_id) AND node_id = sqlc.arg(node_id)
ORDER BY id;

-- LinksOfNode returns every link to a node, of every addon, oldest first.
-- name: LinksOfNode :many
SELECT id, addon_id, object_id, created_by FROM node_links
WHERE node_id = sqlc.arg(node_id)
ORDER BY id;

-- LinksMadeAmong returns the links user made to some of the nodes ids (the
-- explorer's badge): one query for a whole page of a listing.
-- name: LinksMadeAmong :many
SELECT node_id, addon_id, object_id FROM node_links
WHERE created_by = sqlc.arg(user_id) AND node_id IN (sqlc.slice(ids))
ORDER BY id;

-- DeleteLinksMadeBy removes every link an account made, in the transaction
-- that deletes the account: the objects it made go with it (their tables
-- cascade on users), so their links must not stay as orphans under an id.
-- name: DeleteLinksMadeBy :execrows
DELETE FROM node_links WHERE created_by = sqlc.arg(user_id);
