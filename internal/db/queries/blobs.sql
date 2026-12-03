-- Uploads and stored objects in step (migration 00006): finished uploads,
-- upload intents and pending object deletes.

-- name: InsertFinishedUpload :exec
INSERT INTO finished_uploads (upload_id, user_id, node_id, size, finished_at)
VALUES (?, ?, ?, ?, ?);

-- name: GetFinishedUpload :one
SELECT * FROM finished_uploads WHERE upload_id = ?;

-- DeleteOldFinishedUploads forgets the uploads finished before a time.
-- name: DeleteOldFinishedUploads :execrows
DELETE FROM finished_uploads WHERE finished_at < ?;

-- name: InsertUploadIntent :exec
INSERT INTO upload_intents (object_key, upload_id, since) VALUES (?, ?, ?);

-- DeleteUploadIntent removes an intent; 0 rows if it was already gone (the
-- cleanup took it).
-- name: DeleteUploadIntent :execrows
DELETE FROM upload_intents WHERE object_key = ?;

-- name: ListUploadIntents :many
SELECT * FROM upload_intents ORDER BY since, object_key;

-- name: InsertPendingBlobDelete :exec
INSERT OR IGNORE INTO pending_blob_deletes (object_key, since) VALUES (?, ?);

-- name: DeletePendingBlobDelete :exec
DELETE FROM pending_blob_deletes WHERE object_key = ?;

-- ListPendingBlobDeletes returns the oldest pending deletes first.
-- name: ListPendingBlobDeletes :many
SELECT * FROM pending_blob_deletes ORDER BY since, object_key LIMIT ?;

-- BlobKeyInUse reports whether a node, a thumbnail, the version history
-- (history_blobs: an old version kept) or an addon (addon_blobs: a file
-- waiting between two devices, not yet handed to a node) still points to a
-- key. It decides
-- the deletes a row asked for (pending_blob_deletes: a purge, a replaced
-- thumbnail), so it does not read node_events: every event keeps the key the
-- file had then, and reading it would keep content that nothing reads back.
-- The old versions a file can be restored to are those of history_blobs: a
-- path that wants one gone deletes its row first, in the transaction that
-- queues it (internal/history). BlobKeyRefs, for the orphan sweep, reads
-- node_events too on purpose: the sweep only guesses, so it keeps more.
-- name: BlobKeyInUse :one
SELECT count(*) FROM (
    SELECT n.id FROM nodes n WHERE n.object_key = sqlc.arg(key)
    UNION ALL
    SELECT t.node_id FROM thumbnails t WHERE t.object_key = sqlc.arg(key)
    UNION ALL
    SELECT b.node_id FROM history_blobs b WHERE b.object_key = sqlc.arg(key)
    UNION ALL
    SELECT a.key FROM addon_blobs a WHERE a.object_key = sqlc.arg(key) AND a.moved = 0
);

-- BlobKeyRefs tells the orphan sweep whether anything names a key, in one
-- statement (one snapshot of the database): a node (alive or in the trash),
-- a thumbnail, a history event, an old version the version history keeps
-- or an object of an addon (in_use), or an upload intent or a pending delete (queued: a finish
-- storing it, or a delete the cleanup owns).
-- name: BlobKeyRefs :one
SELECT
    CAST(EXISTS (SELECT 1 FROM nodes n WHERE n.object_key = sqlc.arg(key))
      OR EXISTS (SELECT 1 FROM thumbnails t WHERE t.object_key = sqlc.arg(key))
      OR EXISTS (SELECT 1 FROM node_events e WHERE e.object_key = sqlc.arg(key))
      OR EXISTS (SELECT 1 FROM history_blobs b WHERE b.object_key = sqlc.arg(key))
      OR EXISTS (SELECT 1 FROM addon_blobs a WHERE a.object_key = sqlc.arg(key)) AS INTEGER) AS in_use,
    CAST(EXISTS (SELECT 1 FROM upload_intents i WHERE i.object_key = sqlc.arg(key))
      OR EXISTS (SELECT 1 FROM pending_blob_deletes p WHERE p.object_key = sqlc.arg(key)) AS INTEGER) AS queued;

-- OwnedSpaceThumbKeys returns the thumbnail keys of every file in a user's
-- personal space, trash included, to delete with the user's files.
-- name: OwnedSpaceThumbKeys :many
SELECT t.object_key
FROM thumbnails t JOIN nodes n ON n.id = t.node_id JOIN spaces s ON s.id = n.space_id
WHERE s.owner_id = ?;
