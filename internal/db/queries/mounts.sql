-- Mounted spaces (phase 3bis). Builder A owns this file and adds the index
-- queries (children of a folder, apply a folder's diff, by file identity).

-- name: CreateMount :exec
INSERT INTO mounts (space_id, show_hidden) VALUES (?, ?);

-- name: GetMount :one
SELECT * FROM mounts WHERE space_id = ?;

-- name: ListMounts :many
SELECT sqlc.embed(spaces), sqlc.embed(mounts)
FROM spaces JOIN mounts ON mounts.space_id = spaces.id
WHERE spaces.type = 'mounted'
ORDER BY spaces.name, spaces.id;

-- name: SetMountShowHidden :exec
UPDATE mounts SET show_hidden = ? WHERE space_id = ?;

-- name: StartMountScan :exec
UPDATE mounts SET state = 'scanning', scan_started_at = ?, error = '' WHERE space_id = ?;

-- name: SaveMountProgress :exec
UPDATE mounts SET files = ?, dirs = ?, bytes = ?, skipped = ? WHERE space_id = ?;

-- SetMountTrashMark saves the secret of the mark file a mounted space's
-- .trash holds (space.trashDir), only where none is saved yet.
-- name: SetMountTrashMark :execrows
UPDATE mounts SET trash_mark = ? WHERE space_id = ? AND trash_mark IS NULL;

-- name: SetMountState :exec
UPDATE mounts SET state = ?, error = ? WHERE space_id = ?;

-- FinishMountScan records the end of a full scan. scan_finished_at is only
-- set by a scan that went to the end, so a row with scan_started_at newer
-- than it was cut short (a restart): the manager scans it again at start.
-- name: FinishMountScan :exec
UPDATE mounts
SET state = ?, scan_finished_at = ?, files = ?, dirs = ?, bytes = ?, skipped = ?, error = '',
    root_dev = ?, root_ino = ?
WHERE space_id = ?;

-- The index of a mounted space: its live nodes with a rel_path. Trashed
-- nodes (deleted_at set) are Orrby's own and never touched by a scan.

-- name: MountIndexTotals :one
SELECT CAST(coalesce(sum(is_dir = 0), 0) AS INTEGER) AS files,
       CAST(coalesce(sum(is_dir = 1), 0) AS INTEGER) AS dirs,
       CAST(coalesce(sum(size), 0) AS INTEGER) AS bytes
FROM nodes WHERE space_id = ? AND deleted_at IS NULL AND rel_path IS NOT NULL;

-- name: MountIndexChildren :many
SELECT * FROM nodes
WHERE space_id = sqlc.arg(space_id) AND parent_id IS sqlc.narg(parent_id)
  AND deleted_at IS NULL;

-- name: MountIndexByRelPath :one
SELECT * FROM nodes WHERE space_id = ? AND rel_path = ? AND deleted_at IS NULL;

-- name: MountIndexByFileID :many
SELECT * FROM nodes
WHERE space_id = ? AND fs_dev = ? AND fs_ino = ? AND deleted_at IS NULL
ORDER BY rel_path;

-- name: MountIndexDirs :many
SELECT rel_path FROM nodes
WHERE space_id = ? AND is_dir = 1 AND deleted_at IS NULL AND rel_path IS NOT NULL
ORDER BY rel_path;

-- MountIndexPut adds an item found on the disk, or updates the one already
-- at that path (a write made through Orrby racing with a scan).
-- name: MountIndexPut :one
-- A write without a birth time (NULL) keeps the one known for the same
-- inode, and drops it for another inode.
INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, rel_path, mtime,
                   fs_dev, fs_ino, fs_mtime_ns, fs_ctime_ns, fs_btime_ns, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (space_id, rel_path) WHERE rel_path IS NOT NULL AND deleted_at IS NULL
DO UPDATE SET is_dir = excluded.is_dir, size = excluded.size, mtime = excluded.mtime,
    fs_btime_ns = CASE WHEN excluded.fs_dev IS nodes.fs_dev AND excluded.fs_ino IS nodes.fs_ino
                       THEN coalesce(excluded.fs_btime_ns, nodes.fs_btime_ns)
                       ELSE excluded.fs_btime_ns END,
    fs_dev = excluded.fs_dev, fs_ino = excluded.fs_ino, fs_mtime_ns = excluded.fs_mtime_ns,
    fs_ctime_ns = excluded.fs_ctime_ns, updated_at = excluded.updated_at
RETURNING id;

-- MountIndexPutMany is MountIndexPut for several items of one folder in one
-- statement, in the order of the JSON array items (objects with the keys
-- id, name, is_dir, size, mime, rel_path, mtime, fs_dev, fs_ino,
-- fs_mtime_ns, fs_ctime_ns and fs_btime_ns, null for NULL). The triggers on
-- nodes still fire once per item, in that order. Each statement that
-- writes nodes opens a statement journal and makes the name index (FTS5)
-- write out what it holds: once per item, that cost more than the items
-- themselves on a first scan (issue #147).
-- name: MountIndexPutMany :exec
INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, rel_path, mtime,
                   fs_dev, fs_ino, fs_mtime_ns, fs_ctime_ns, fs_btime_ns, created_at, updated_at)
SELECT json_extract(j.value, '$.id'), sqlc.arg(space_id), sqlc.narg(parent_id),
       json_extract(j.value, '$.name'), json_extract(j.value, '$.is_dir'),
       json_extract(j.value, '$.size'), json_extract(j.value, '$.mime'),
       json_extract(j.value, '$.rel_path'), json_extract(j.value, '$.mtime'),
       json_extract(j.value, '$.fs_dev'), json_extract(j.value, '$.fs_ino'),
       json_extract(j.value, '$.fs_mtime_ns'), json_extract(j.value, '$.fs_ctime_ns'),
       json_extract(j.value, '$.fs_btime_ns'), sqlc.arg(now), sqlc.arg(now)
FROM json_each(sqlc.arg(items)) AS j
WHERE true
ORDER BY j.key
ON CONFLICT (space_id, rel_path) WHERE rel_path IS NOT NULL AND deleted_at IS NULL
DO UPDATE SET is_dir = excluded.is_dir, size = excluded.size, mtime = excluded.mtime,
    fs_btime_ns = CASE WHEN excluded.fs_dev IS nodes.fs_dev AND excluded.fs_ino IS nodes.fs_ino
                       THEN coalesce(excluded.fs_btime_ns, nodes.fs_btime_ns)
                       ELSE excluded.fs_btime_ns END,
    fs_dev = excluded.fs_dev, fs_ino = excluded.fs_ino, fs_mtime_ns = excluded.fs_mtime_ns,
    fs_ctime_ns = excluded.fs_ctime_ns, updated_at = excluded.updated_at;

-- name: MountIndexUpdate :exec
UPDATE nodes
SET size = ?, mtime = ?, fs_dev = ?, fs_ino = ?, fs_mtime_ns = ?, fs_ctime_ns = ?, fs_btime_ns = ?,
    updated_at = ?
WHERE id = ? AND deleted_at IS NULL;

-- MountIndexMove gives a node the path where the scanner found its file,
-- only while it still is the live node at the path the scanner knew (as
-- MountIndexForget): a node Orrby moved or trashed meanwhile stays.
-- name: MountIndexMove :execrows
UPDATE nodes
SET parent_id = sqlc.narg(parent_id), name = sqlc.arg(name), rel_path = sqlc.narg(new_rel),
    size = sqlc.arg(size), mtime = sqlc.narg(mtime), fs_dev = sqlc.narg(fs_dev), fs_ino = sqlc.narg(fs_ino),
    fs_mtime_ns = sqlc.narg(fs_mtime_ns), fs_ctime_ns = sqlc.narg(fs_ctime_ns),
    fs_btime_ns = sqlc.narg(fs_btime_ns), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND rel_path = sqlc.narg(old_rel) AND deleted_at IS NULL;

-- MountIndexRevoke removes the access entries of a folder whose identity
-- the scanner could only guess (found by its inode on a file system without
-- birth times), and of everything below it: the items below keep their
-- nodes by their paths, which only hold if the guess was right.
-- name: MountIndexRevoke :execrows
DELETE FROM acl_entries
WHERE acl_entries.space_id = sqlc.arg(space_id) AND acl_entries.node_id IN (
    SELECT id FROM nodes
    WHERE nodes.space_id = sqlc.arg(space_id) AND deleted_at IS NULL
      AND (rel_path = sqlc.arg(rel) OR substr(rel_path, 1, length(sqlc.arg(rel)) + 1) = sqlc.arg(rel) || '/'));

-- MountIndexRewritePaths gives the live nodes below old_prefix the path
-- below new_prefix (a folder renamed or moved outside Orrby).
-- name: MountIndexRewritePaths :exec
UPDATE nodes
SET rel_path = sqlc.arg(new_prefix) || substr(rel_path, length(sqlc.arg(old_prefix)) + 1)
WHERE space_id = sqlc.arg(space_id) AND deleted_at IS NULL AND rel_path IS NOT NULL
  AND substr(rel_path, 1, length(sqlc.arg(old_prefix)) + 1) = sqlc.arg(old_prefix) || '/';

-- MountIndexForget removes a node gone from the disk, with its subtree, its
-- access entries and links (ON DELETE CASCADE), but only while it still is
-- the live node at that path: a node trashed or moved by Orrby meanwhile
-- stays.
-- name: MountIndexForget :execrows
DELETE FROM nodes WHERE id = ? AND rel_path = ? AND deleted_at IS NULL;

-- name: MountIndexCount :one
SELECT count(*) FROM nodes WHERE space_id = ? AND deleted_at IS NULL AND rel_path IS NOT NULL;

-- MountIndexTouch records a scanned folder's own dates, while the node at
-- that path still is that folder (same identity).
-- name: MountIndexTouch :exec
UPDATE nodes SET mtime = ?, fs_mtime_ns = ?, fs_ctime_ns = ?
WHERE space_id = ? AND rel_path = ? AND fs_dev = ? AND fs_ino = ? AND deleted_at IS NULL;

-- MountIndexHolds tells whether the index still keeps an item at rel: a
-- live one at that path, or one in the trash sitting there on the disk.
-- name: MountIndexHolds :one
SELECT EXISTS (
    SELECT 1 FROM nodes
    WHERE space_id = sqlc.arg(space_id)
        AND ((deleted_at IS NULL AND rel_path = sqlc.arg(rel))
            OR trash_rel_path = sqlc.arg(rel))
) AS held;
