-- DeleteOwnedSpaces deletes a user's personal space; its nodes, their history
-- and its access entries go with it (ON DELETE CASCADE).
-- name: DeleteOwnedSpaces :execrows
DELETE FROM spaces WHERE owner_id = ?;

-- name: CreateSpace :one
INSERT INTO spaces (name, type, owner_id, root_path, read_only)
VALUES (?, ?, ?, ?, ?)
RETURNING *;

-- ListSpaces lists the spaces in use: a deleted team space (#272) is left
-- out of the sidebar, search, recents, favorites, the trash and the history.
-- name: ListSpaces :many
SELECT * FROM spaces WHERE deleted_at IS NULL ORDER BY name, id;

-- name: ListSpaceRootACL :many
SELECT * FROM acl_entries
WHERE space_id = ? AND node_id IS NULL
ORDER BY principal_type, principal_id;

-- name: SetSpaceRootACL :exec
INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
VALUES (?, NULL, ?, ?, ?)
ON CONFLICT (space_id, principal_type, principal_id) WHERE node_id IS NULL
DO UPDATE SET level = excluded.level;

-- name: DeleteSpaceRootACL :execrows
DELETE FROM acl_entries
WHERE space_id = ? AND node_id IS NULL AND principal_type = ? AND principal_id = ?;

-- name: UpdateMountedSpace :exec
UPDATE spaces SET name = ?, read_only = ? WHERE id = ? AND type = 'mounted';

-- DeleteMountedSpace deletes a mounted space and its index (nodes, access
-- entries, history and mounts row go with it, ON DELETE CASCADE). The folder
-- on the disk is not touched.
-- name: DeleteMountedSpace :execrows
DELETE FROM spaces WHERE id = ? AND type = 'mounted';

-- CreateMountedNode adds an item a route just made on the disk of a mounted
-- space to its index, with its path and file identity (the scanner then
-- finds it in place).
-- name: CreateMountedNode :one
INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, rel_path,
                   fs_dev, fs_ino, fs_mtime_ns, fs_ctime_ns, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- MoveMountedPaths gives the live item at old_rel of a mounted space, and
-- every live item under it, the path new_rel (a rename or a move made by a
-- route on the disk).
-- name: MoveMountedPaths :execrows
UPDATE nodes SET rel_path = sqlc.arg(new_rel) || substr(rel_path, length(sqlc.arg(old_rel)) + 1)
WHERE space_id = sqlc.arg(space_id) AND deleted_at IS NULL
    AND (rel_path = sqlc.arg(old_rel)
        OR substr(rel_path, 1, length(sqlc.arg(old_rel)) + 1) = sqlc.arg(old_rel) || '/');

-- TrashMountedPaths records where the items of a trash batch of a mounted
-- space now sit on the disk: the item at old_rel went to trash_rel, the
-- ones below it keep their place below it. rel_path keeps where they were.
-- name: TrashMountedPaths :execrows
UPDATE nodes SET trash_rel_path = sqlc.arg(trash_rel) || substr(rel_path, length(sqlc.arg(old_rel)) + 1)
WHERE space_id = sqlc.arg(space_id) AND trash_batch = sqlc.arg(trash_batch)
    AND (rel_path = sqlc.arg(old_rel)
        OR substr(rel_path, 1, length(sqlc.arg(old_rel)) + 1) = sqlc.arg(old_rel) || '/');

-- RestoreMountedPaths moves the items of a trash batch back out of the
-- trash: the item that was at old_rel is now at new_rel. Run it before the
-- batch is cleared.
-- name: RestoreMountedPaths :execrows
UPDATE nodes SET rel_path = sqlc.arg(new_rel) || substr(rel_path, length(sqlc.arg(old_rel)) + 1),
    trash_rel_path = NULL
WHERE space_id = sqlc.arg(space_id) AND trash_batch = sqlc.arg(trash_batch)
    AND (rel_path = sqlc.arg(old_rel)
        OR substr(rel_path, 1, length(sqlc.arg(old_rel)) + 1) = sqlc.arg(old_rel) || '/');

-- ListMountedSpaceNames lists the names of the mounted spaces, to refuse a
-- second one with the same name.
-- name: ListMountedSpaceNames :many
SELECT id, name FROM spaces WHERE type = 'mounted';

-- GetLiveNodeByRelPath finds the live item of a mounted space at a path: a
-- route that made it on the disk adopts the node the scanner may already
-- have made for it.
-- name: GetLiveNodeByRelPath :one
SELECT * FROM nodes
WHERE space_id = ? AND rel_path = ? AND deleted_at IS NULL;

-- CountMountedDirsWithFileID counts the live folders of a mounted space with
-- a file identity: a new mount root that is one of them sits inside that
-- space (a bind mount of one of its folders).
-- name: CountMountedDirsWithFileID :one
SELECT COUNT(*) FROM nodes
WHERE space_id = ? AND fs_dev = ? AND fs_ino = ? AND is_dir AND deleted_at IS NULL;

-- SetMountedDirTimes records the times a folder of a mounted space had when
-- a listing scanned it.
-- name: SetMountedDirTimes :exec
UPDATE nodes SET fs_mtime_ns = ?, fs_ctime_ns = ? WHERE id = ? AND deleted_at IS NULL;

-- SetMountRootTimes records the times the root of a mounted space had when
-- a listing scanned it.
-- name: SetMountRootTimes :exec
UPDATE mounts SET root_mtime_ns = ?, root_ctime_ns = ? WHERE space_id = ?;

-- ---- Team spaces (#272) ----
-- A team space is a managed space without an owner. Deleting one is soft
-- (spaces.deleted_at, owner's decision, 2026-11-25): it is gone from every
-- route (GetSpace and ListSpaces leave it out), an administrator restores it
-- within 30 days, then the hourly purge deletes it for good.

-- GetSpaceAny reads a space, deleted or not (the purges, the admin routes).
-- name: GetSpaceAny :one
SELECT * FROM spaces WHERE id = ?;

-- ListAllTeamSpaces gives every team space, deleted ones included, with the
-- bytes of its files, trash included (as SpaceUsedBytes, files.sql).
-- name: ListAllTeamSpaces :many
SELECT s.*, CAST(coalesce((SELECT sum(n.size) FROM nodes n WHERE n.space_id = s.id), 0) AS INTEGER) AS used_bytes
FROM spaces s
WHERE s.type = 'managed' AND s.owner_id IS NULL
ORDER BY s.name, s.id;

-- name: CreateTeamSpace :one
INSERT INTO spaces (name, type) VALUES (@name, 'managed') RETURNING *;

-- name: RenameTeamSpace :execrows
UPDATE spaces SET name = @name
WHERE id = @id AND type = 'managed' AND owner_id IS NULL AND deleted_at IS NULL;

-- SetTeamSpaceDeleted deletes (a date) or restores (NULL) a team space.
-- name: SetTeamSpaceDeleted :execrows
UPDATE spaces SET deleted_at = sqlc.narg('deleted_at')
WHERE id = @id AND type = 'managed' AND owner_id IS NULL;

-- ClearSpaceRootACL drops every entry of a space's root (the access of a
-- team space is saved as a whole list).
-- name: ClearSpaceRootACL :execrows
DELETE FROM acl_entries WHERE space_id = ? AND node_id IS NULL;

-- ListGroupAccess gives the entries of a group in the team spaces in use,
-- the root's (node_id NULL) and the folders'.
-- name: ListGroupAccess :many
SELECT a.space_id, s.name AS space_name, a.node_id, a.level
FROM acl_entries a JOIN spaces s ON s.id = a.space_id
WHERE a.principal_type = 'group' AND a.principal_id = ?
    AND s.type = 'managed' AND s.owner_id IS NULL AND s.deleted_at IS NULL
ORDER BY s.name, s.id, a.node_id;

-- ListPurgeableTeamSpaces gives the team spaces deleted before a date.
-- name: ListPurgeableTeamSpaces :many
SELECT id FROM spaces
WHERE type = 'managed' AND owner_id IS NULL AND deleted_at IS NOT NULL AND deleted_at <= ?
ORDER BY id;

-- SpaceBlobKeys gives the blob keys of every file of a space, trash
-- included, and of its old versions, to delete with the space.
-- name: SpaceBlobKeys :many
SELECT CAST(n.object_key AS TEXT) AS object_key FROM nodes n
WHERE n.space_id = sqlc.arg(space_id) AND n.object_key IS NOT NULL
UNION ALL
SELECT b.object_key FROM history_blobs b WHERE b.space_id = sqlc.arg(space_id);

-- SpaceThumbKeys gives the thumbnail keys of the files of a space.
-- name: SpaceThumbKeys :many
SELECT t.object_key FROM thumbnails t JOIN nodes n ON n.id = t.node_id
WHERE n.space_id = ?;

-- DeleteSpaceShareLinks, DeleteSpaceAddonSaves and DeleteSpaceTasks
-- delete, before a team space is purged, the rows of other tables that name
-- one of its nodes without a foreign key: public links, addon saves, and the
-- tasks that are not running (a running task ends on its own and the daily
-- purge of tasks takes it) (#272).
-- name: DeleteSpaceShareLinks :exec
DELETE FROM share_links WHERE node_id IN (SELECT n.id FROM nodes n WHERE n.space_id = sqlc.arg(space_id));

-- name: DeleteSpaceAddonSaves :exec
DELETE FROM addon_blob_saves WHERE node_id IN (SELECT n.id FROM nodes n WHERE n.space_id = sqlc.arg(space_id));

-- name: DeleteSpaceTasks :exec
DELETE FROM tasks WHERE state <> 'running' AND (
    input_node_id IN (SELECT n.id FROM nodes n WHERE n.space_id = sqlc.arg(space_id))
    OR output_node_id IN (SELECT n.id FROM nodes n WHERE n.space_id = sqlc.arg(space_id)));

-- DeleteSpaceNodeChanges deletes the change feed of a purged team space but
-- its "delete" changes (#272).
-- name: DeleteSpaceNodeChanges :exec
DELETE FROM node_changes WHERE space_id = ? AND kind <> 'delete';

-- DeleteDeletedTeamSpace deletes, for good, a team space deleted before:
-- its nodes, versions, entries and rules go with it (ON DELETE CASCADE).
-- name: DeleteDeletedTeamSpace :execrows
DELETE FROM spaces
WHERE id = ? AND type = 'managed' AND owner_id IS NULL AND deleted_at IS NOT NULL;
