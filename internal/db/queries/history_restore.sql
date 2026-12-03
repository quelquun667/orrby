-- The restore of the version history (B3, internal/history/restore.go):
-- an old version made the content again, or a file, a folder or a space
-- root put back as it was at a date, in short write transactions of at most
-- 500 changes.

-- HistoryMaxLineID is the id of the last history line: the lines a restore
-- writes are those after it.
-- name: HistoryMaxLineID :one
SELECT CAST(coalesce(max(id), 0) AS INTEGER) AS id FROM node_history;

-- HistoryLastAt is the date of the last line of a space (index
-- node_history_at): a restore is dated at least there, so that the state
-- just before it rebuilds at its date minus one second.
-- name: HistoryLastAt :one
SELECT CAST(coalesce(max(at), 0) AS INTEGER) AS at FROM node_history WHERE space_id = ?;

-- HistoryStampLines dates the lines a restore wrote (the triggers date by
-- unixepoch(), which may tick during a long transaction): one instant.
-- name: HistoryStampLines :exec
UPDATE node_history SET at = sqlc.arg(at) WHERE id > sqlc.arg(after_id);

-- HistoryBlobByKey reads the owner of an old content (sql.ErrNoRows: not
-- kept as an old version).
-- name: HistoryBlobByKey :one
SELECT * FROM history_blobs WHERE object_key = ?;

-- HistoryTakeBlob forgets an old content that is a node's content again
-- (node_history_content does it while recording; this holds when not).
-- name: HistoryTakeBlob :exec
DELETE FROM history_blobs WHERE object_key = ?;

-- HistoryReleaseBlob keeps the content a node no longer names as an old
-- version of that node, dated at the restore (node_history_content wrote
-- the row while recording, with unixepoch(); the date becomes the
-- restore's). Another node's row is never taken over.
-- name: HistoryReleaseBlob :exec
INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at)
VALUES (sqlc.arg(object_key), sqlc.arg(node_id), sqlc.arg(space_id), sqlc.arg(size), sqlc.arg(released_at))
ON CONFLICT (object_key) DO UPDATE SET released_at = excluded.released_at
WHERE history_blobs.node_id = excluded.node_id;

-- HistoryRenameNode gives a node a temporary name inside a restore (two
-- items that swapped their names).
-- name: HistoryRenameNode :exec
UPDATE nodes SET name = ? WHERE id = ?;

-- HistorySpaceNodes lists every node of a space, in the trash too: the
-- items a restore of the space root may change.
-- name: HistorySpaceNodes :many
SELECT * FROM nodes WHERE space_id = ?;

-- HistoryCreateNodeWithDates creates again a node deleted for good, with
-- its old id and dates, and its inheritance flags (a node that was narrowed
-- comes back with the inheritance cut and hidden).
-- name: HistoryCreateNodeWithDates :exec
INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key, sha256, created_at, updated_at, thumb_state,
                   inherit_acl, hidden_without_access)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- HistoryLiveChildByName reads the live node named name in a folder: who
-- holds a name a restore puts back (sql.ErrNoRows: nobody). Two queries,
-- for the root and for a folder, so that each uses its partial unique index
-- (nodes_root_name, nodes_sibling_name): "parent_id IS ?" would use
-- neither and read every child of the folder.
-- name: HistoryLiveChildByName :one
SELECT * FROM nodes
WHERE space_id = sqlc.arg(space_id) AND parent_id = sqlc.arg(parent_id) AND name = sqlc.arg(name)
  AND deleted_at IS NULL;

-- name: HistoryLiveRootByName :one
SELECT * FROM nodes
WHERE space_id = sqlc.arg(space_id) AND parent_id IS NULL AND name = sqlc.arg(name)
  AND deleted_at IS NULL;
