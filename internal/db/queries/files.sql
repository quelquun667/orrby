-- The files routes (internal/api/files.go): listings, rename and move, the
-- trash. The trash model is at the top of nodes.sql.

-- SpaceUsedBytes is the size of the files in a space, trash included.
-- name: SpaceUsedBytes :one
SELECT CAST(coalesce(sum(size), 0) AS INTEGER) AS used_bytes
FROM nodes WHERE space_id = ?;

-- SpaceNarrowed tells whether some node of a space, trash included, may be out
-- of reach of someone who lists its root: it breaks inheritance (a node that
-- keeps it takes nothing away from the level at the root, and a hidden node
-- is hidden only from those whose level on it is none, which takes a node
-- that breaks inheritance), or (when dot_names is 1: a mounted space that
-- hides them) has a name starting with a dot. See access.SpaceReach. The
-- search stops at the first such node.
-- name: SpaceNarrowed :one
SELECT EXISTS (
    SELECT 1 FROM nodes
    WHERE space_id = sqlc.arg(space_id)
      AND (inherit_acl = 0
           OR (CAST(sqlc.arg(dot_names) AS INTEGER) = 1 AND substr(name, 1, 1) = '.'))
) AS narrowed;

-- OutlineNodes returns the given nodes and every folder above them, each
-- once, trashed ones included (the caller leaves them out, and checks the
-- space): the ways down to the nodes that grant a person something when the
-- space root gives them nothing (access.OutlineOf). The ids are looked up by
-- key: a filter on the space here made SQLite read the whole space (35 ms
-- for 50,000 nodes instead of under 1).
-- name: OutlineNodes :many
WITH RECURSIVE up(id) AS (
    SELECT n.id FROM nodes n
    WHERE n.id IN (sqlc.slice(ids))
    UNION
    SELECT p.parent_id FROM nodes p JOIN up ON p.id = up.id
    WHERE p.parent_id IS NOT NULL
)
SELECT nodes.* FROM up JOIN nodes ON nodes.id = up.id;

-- ListChildren returns the live nodes of a folder (a NULL parent_id is the
-- space root), folders first then by name.
-- name: ListChildren :many
SELECT * FROM nodes n
WHERE n.space_id = sqlc.arg(space_id) AND n.parent_id IS sqlc.narg(parent_id) AND n.deleted_at IS NULL
ORDER BY n.is_dir DESC, n.name, n.id;

-- ZipChildren returns at most `most` live nodes of a folder, in no order:
-- a zip reads a tree folder by folder, within one budget of rows.
-- name: ZipChildren :many
SELECT * FROM nodes n
WHERE n.space_id = sqlc.arg(space_id) AND n.parent_id = sqlc.arg(parent_id) AND n.deleted_at IS NULL
LIMIT sqlc.arg(most);

-- ListGrandchildren returns the live nodes inside the live folders of a
-- folder (a NULL parent_id is the space root): what the child counts of a
-- listing count, once the caller's access has picked what they see.
-- A child always lives in the space of its parent (the foreign key
-- (space_id, parent_id) of nodes): c names that space, so each folder reads
-- its children through nodes_parent (space_id, parent_id). Without it the
-- plan scanned c once per folder (#348).
-- name: ListGrandchildren :many
SELECT sqlc.embed(c) FROM nodes c
WHERE c.space_id = sqlc.arg(space_id) AND c.deleted_at IS NULL
    AND c.parent_id IN (
        SELECT p.id FROM nodes p
        WHERE p.space_id = sqlc.arg(space_id) AND p.parent_id IS sqlc.narg(parent_id)
            AND p.deleted_at IS NULL AND p.is_dir);

-- name: UpdateNodePlace :one
UPDATE nodes SET name = ?, parent_id = ? WHERE id = ?
RETURNING *;

-- SubtreeNodes returns a node and every node under it, trashed or not, each
-- with its depth below the node (0 for the node), parents before children.
-- name: SubtreeNodes :many
WITH RECURSIVE down(id, depth) AS (
    SELECT n.id, 0 FROM nodes n WHERE n.id = sqlc.arg(id)
    UNION ALL
    SELECT c.id, down.depth + 1 FROM nodes c JOIN down ON c.parent_id = down.id
)
SELECT sqlc.embed(nodes), CAST(down.depth AS INTEGER) AS depth
FROM down JOIN nodes ON nodes.id = down.id
ORDER BY down.depth, nodes.id;

-- TrashedWithIDs returns the nodes under a trashed node that were trashed
-- with it (the same trash_batch): what restoring it brings back. Nodes
-- trashed earlier on their own stay in the trash, with what is under them.
-- name: TrashedWithIDs :many
WITH RECURSIVE down(id) AS (
    SELECT c.id FROM nodes c WHERE c.parent_id = sqlc.arg(id) AND c.trash_batch = sqlc.arg(trash_batch)
    UNION ALL
    SELECT c.id FROM nodes c JOIN down ON c.parent_id = down.id WHERE c.trash_batch = sqlc.arg(trash_batch)
)
SELECT id FROM down;

-- SetDeletedAt trashes (a time and a trash batch) or restores (NULL and
-- NULL) a batch of nodes.
-- name: SetDeletedAt :execrows
UPDATE nodes SET deleted_at = sqlc.narg(deleted_at), trash_batch = sqlc.narg(trash_batch)
WHERE id IN (sqlc.slice(ids));

-- name: RestoreNode :one
UPDATE nodes SET deleted_at = NULL, trash_batch = NULL, parent_id = ?, name = ? WHERE id = ?
RETURNING *;

-- ListTopTrash returns the top-level items of a space's trash: trashed nodes
-- whose parent is the root or a live folder, newest first. child_count is the
-- number of items trashed with a folder directly inside it.
-- name: ListTopTrash :many
SELECT sqlc.embed(n),
    CAST((SELECT count(*) FROM nodes c WHERE c.parent_id = n.id AND c.trash_batch = n.trash_batch) AS INTEGER) AS child_count
FROM nodes n LEFT JOIN nodes p ON p.id = n.parent_id
WHERE n.space_id = ? AND n.deleted_at IS NOT NULL AND (n.parent_id IS NULL OR p.deleted_at IS NULL)
ORDER BY n.deleted_at DESC, n.name, n.id;

-- ListPurgeableTrash returns, in every space, the trashed nodes trashed
-- before a time whose parent is not itself trashed before it: deleting them
-- deletes everything trashed before that time.
-- name: ListPurgeableTrash :many
SELECT n.id FROM nodes n LEFT JOIN nodes p ON p.id = n.parent_id
WHERE n.deleted_at < sqlc.arg(before)
    AND (n.parent_id IS NULL OR p.deleted_at IS NULL OR p.deleted_at >= sqlc.arg(before))
    -- The trash of a deleted team space does not expire during its 30 days:
    -- restored, the space comes back as it was (#272).
    AND NOT EXISTS (SELECT 1 FROM spaces sp WHERE sp.id = n.space_id AND sp.deleted_at IS NOT NULL)
ORDER BY n.id;

-- SubtreeBlobKeys returns the blob keys of a node and every node under it,
-- trashed or not: their files, their thumbnails and their old versions
-- (history_blobs: deleting a node for good erases them, owner's decision,
-- 2026-11-19; the trigger history_blobs_node_gone queues them too, this
-- list deletes them right after the commit).
-- name: SubtreeBlobKeys :many
WITH RECURSIVE down(id, object_key) AS (
    SELECT n.id, n.object_key FROM nodes n WHERE n.id = sqlc.arg(id)
    UNION ALL
    SELECT c.id, c.object_key FROM nodes c JOIN down ON c.parent_id = down.id
)
SELECT CAST(down.object_key AS TEXT) AS object_key FROM down WHERE down.object_key IS NOT NULL
UNION ALL
SELECT t.object_key FROM thumbnails t JOIN down ON t.node_id = down.id
UNION ALL
SELECT b.object_key FROM history_blobs b JOIN down ON b.node_id = down.id;

-- DeleteNodes deletes nodes; the nodes under them, their history, access
-- entries and thumbnails go with them (ON DELETE CASCADE).
-- name: DeleteNodes :execrows
DELETE FROM nodes WHERE id IN (sqlc.slice(ids));

-- SpaceNodeCount returns how many nodes a space holds, trash included.
-- name: SpaceNodeCount :one
SELECT COUNT(*) FROM nodes WHERE space_id = ?;

-- SpaceLeafIDs returns up to max_rows nodes of a space that hold no other
-- node: deleting them first, then the folders they emptied, keeps every
-- delete shallow (no cascade) and every transaction short.
-- name: SpaceLeafIDs :many
SELECT n.id FROM nodes n
WHERE n.space_id = sqlc.arg(space_id)
    AND NOT EXISTS (SELECT 1 FROM nodes c WHERE c.space_id = n.space_id AND c.parent_id = n.id)
LIMIT sqlc.arg(max_rows);

-- NodesObjectKeys returns the object keys of the files among these nodes.
-- name: NodesObjectKeys :many
SELECT CAST(object_key AS TEXT) AS object_key FROM nodes
WHERE id IN (sqlc.slice(ids)) AND object_key IS NOT NULL;

-- NodesThumbKeys returns the thumbnail keys of these nodes.
-- name: NodesThumbKeys :many
SELECT object_key FROM thumbnails WHERE node_id IN (sqlc.slice(ids));

-- OwnedSpaceIDs returns the ids of a user's personal spaces.
-- name: OwnedSpaceIDs :many
SELECT id FROM spaces WHERE owner_id = ?;

-- OwnedSpaceBlobKeys returns the blob keys of every file in a user's
-- personal space, trash included, and of their old versions
-- (history_blobs), to delete once the user is gone.
-- name: OwnedSpaceBlobKeys :many
SELECT CAST(n.object_key AS TEXT) AS object_key
FROM nodes n JOIN spaces s ON s.id = n.space_id
WHERE s.owner_id = sqlc.arg(owner_id) AND n.object_key IS NOT NULL
UNION ALL
SELECT b.object_key FROM history_blobs b JOIN spaces s ON s.id = b.space_id
WHERE s.owner_id = sqlc.arg(owner_id);

-- ChildrenPage returns at most `most` live nodes of a folder (parent_id NULL
-- for a space's root) whose name sorts after `after`, by name: a folder read
-- page by page (GET .../entries, the drive's PROPFIND).
-- name: ChildrenPage :many
SELECT * FROM nodes n
WHERE n.space_id = sqlc.arg(space_id) AND n.parent_id IS sqlc.narg(parent_id) AND n.deleted_at IS NULL
    AND n.name > sqlc.arg(after)
ORDER BY n.name
LIMIT sqlc.arg(most);

-- ChildByName returns the live node of a folder (parent_id NULL for a
-- space's root) named exactly name, if any: a path resolved name by name
-- without listing each folder (GET .../entries?name=).
-- name: ChildByName :many
SELECT * FROM nodes n
WHERE n.space_id = sqlc.arg(space_id) AND n.parent_id IS sqlc.narg(parent_id) AND n.deleted_at IS NULL
    AND n.name = sqlc.arg(name);
