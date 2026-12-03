-- Per-folder permissions and effective access (issue #273). The levels are
-- computed by internal/access; these queries only read and write the rows.

-- ListNodeACL gives a node's own entries.
-- name: ListNodeACL :many
SELECT * FROM acl_entries
WHERE space_id = ? AND node_id = ?
ORDER BY principal_type, principal_id;

-- name: DeleteNodeACL :exec
DELETE FROM acl_entries WHERE space_id = ? AND node_id = ?;

-- name: InsertNodeACL :exec
INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
VALUES (?, ?, ?, ?, ?);

-- SetNodeAccessFlags sets a live node's inheritance and hidden flags (the
-- history's trigger node_history_narrowed records the change).
-- name: SetNodeAccessFlags :execrows
UPDATE nodes SET inherit_acl = ?, hidden_without_access = ?
WHERE id = ? AND deleted_at IS NULL;

-- SearchPrincipalGroups and SearchPrincipalUsers feed GET /principals: names
-- containing q, whatever the (ASCII) case, by name; q empty matches all.
-- name: SearchPrincipalGroups :many
SELECT id, name FROM groups
WHERE instr(lower(name), lower(sqlc.arg(q))) > 0
ORDER BY name, id
LIMIT sqlc.arg(max);

-- name: SearchPrincipalUsers :many
SELECT id, username FROM users
WHERE disabled = 0 AND instr(lower(username), lower(sqlc.arg(q))) > 0
ORDER BY username, id
LIMIT sqlc.arg(max);

-- HasFullEntry says whether a person has "Full control" through an entry,
-- their own or a group's, somewhere in a space that is not a personal one
-- (and not a deleted team space, nor a node in the trash): GET /principals
-- is theirs to call.
-- name: HasFullEntry :one
SELECT EXISTS (
    SELECT 1 FROM acl_entries a
    JOIN spaces s ON s.id = a.space_id
    LEFT JOIN nodes n ON n.id = a.node_id
    WHERE a.level = 'full' AND s.owner_id IS NULL AND s.deleted_at IS NULL
      AND (a.node_id IS NULL OR n.deleted_at IS NULL)
      AND ((a.principal_type = 'user' AND a.principal_id = sqlc.arg(user_id))
        OR (a.principal_type = 'group' AND a.principal_id IN (
            SELECT gm.group_id FROM group_members gm WHERE gm.user_id = sqlc.arg(user_id))))
) AS has_full;

-- ListAccessNodes gives the live nodes of a space that have entries of their
-- own, cut the inheritance or hide themselves: the "other folders" of a
-- person's effective access.
-- name: ListAccessNodes :many
SELECT * FROM nodes
WHERE nodes.space_id = sqlc.arg(space_id) AND nodes.deleted_at IS NULL
  AND (nodes.inherit_acl = 0 OR nodes.hidden_without_access = 1
    OR nodes.id IN (SELECT a.node_id FROM acl_entries a WHERE a.space_id = sqlc.arg(space_id) AND a.node_id IS NOT NULL))
ORDER BY nodes.id
LIMIT 1000;

-- ListPersonGrantNodes returns the nodes of a space whose own entries give a
-- person (the user, or one of their groups) a level above none: where the
-- ways down start when the space root gives them nothing (spaceOutline). It
-- reads their entries only, by the principal index: a person with no grant
-- in a space of 20,000 entries pays a short read, not all of them (#336).
-- name: ListPersonGrantNodes :many
-- The slice comes last: sqlc numbers the other parameters, and SQLite gives
-- the slice's plain ones the numbers after them. The unary + keeps SQLite
-- off the space index (all the entries of the space) and on the principal
-- one (the person's entries): 8 ms against 0.07 ms for 20,000 entries.
SELECT DISTINCT node_id FROM acl_entries
WHERE +space_id = sqlc.arg(space_id) AND node_id IS NOT NULL AND level <> 'none'
  AND ((principal_type = 'user' AND principal_id = sqlc.arg(user_id))
    OR (principal_type = 'group' AND principal_id IN (sqlc.slice(group_ids))));

-- ListNodesACL returns every access entry on the given nodes of a space,
-- whoever they are for (an entry of someone else does not change a
-- person's level, but the caller hands whole nodes to access.Effective).
-- name: ListNodesACL :many
SELECT * FROM acl_entries
WHERE space_id = sqlc.arg(space_id) AND node_id IN (sqlc.slice(ids));
