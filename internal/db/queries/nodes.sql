-- Files and folders. A node is live when deleted_at IS NULL. Trashing a
-- folder stamps it and every live node under it with the same deleted_at, so
-- a live node always has a live parent, and restoring a folder brings back
-- exactly what was trashed with it.

-- name: GetNode :one
SELECT * FROM nodes WHERE id = ?;

-- NodeAncestors returns the node and its ancestors, from the one at the space
-- root down to the node itself.
-- name: NodeAncestors :many
WITH RECURSIVE up(id, parent_id, depth) AS (
    SELECT n.id, n.parent_id, 0 FROM nodes n WHERE n.id = sqlc.arg(id)
    UNION ALL
    SELECT p.id, p.parent_id, up.depth + 1 FROM nodes p JOIN up ON p.id = up.parent_id
)
SELECT nodes.* FROM up JOIN nodes ON nodes.id = up.id
ORDER BY up.depth DESC;

-- ListChildNames returns the names of the live nodes in a folder (a NULL
-- parent_id is the space root), to pick a free name.
-- name: ListChildNames :many
SELECT name FROM nodes
WHERE space_id = sqlc.arg(space_id) AND parent_id IS sqlc.narg(parent_id) AND deleted_at IS NULL;

-- name: CreateNode :one
INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key, sha256, created_at, updated_at, thumb_state)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: InsertNodeEvent :exec
INSERT INTO node_events (node_id, space_id, type, old_parent_id, old_name, object_key, size, at, user_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- GetSpace reads a space in use: a deleted team space (spaces.deleted_at,
-- #272) is gone from every route, as if it did not exist. The purges and
-- Administration > Team spaces read it with GetSpaceAny (spaces.sql).
-- name: GetSpace :one
SELECT * FROM spaces WHERE id = ? AND deleted_at IS NULL;

-- name: GetPersonalSpace :one
SELECT * FROM spaces WHERE owner_id = ? AND type = 'managed';

-- ListSpaceACL returns every access entry of a space: on its root (node_id
-- NULL) and on its nodes.
-- name: ListSpaceACL :many
SELECT * FROM acl_entries WHERE space_id = ? ORDER BY node_id, principal_type, principal_id;
