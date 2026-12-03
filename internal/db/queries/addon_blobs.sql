-- The own objects of the addons (Host.Blobs, migration 00029).

-- name: GetAddonBlob :one
SELECT * FROM addon_blobs WHERE addon_id = ? AND key = ?;

-- name: InsertAddonBlob :exec
INSERT INTO addon_blobs (addon_id, key, owner_id, object_key, size, sha256, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- DeleteAddonBlob deletes the row; the trigger addon_blobs_delete_object
-- queues its object for delete unless it was moved into a file.
-- name: DeleteAddonBlob :execrows
DELETE FROM addon_blobs WHERE addon_id = ? AND key = ?;

-- MarkAddonBlobMoved hands the object over to a file before the row goes.
-- name: MarkAddonBlobMoved :execrows
UPDATE addon_blobs SET moved = 1 WHERE addon_id = ? AND key = ? AND object_key = ?;

-- ListAddonBlobKeys lists an addon's objects. A Put adds its row when its
-- object is whole, so an object being written is never listed.
-- name: ListAddonBlobKeys :many
SELECT key FROM addon_blobs WHERE addon_id = ? AND moved = 0 ORDER BY key;

-- The file SaveAs made of an object (addon_blob_saves).
-- name: InsertAddonBlobSave :exec
INSERT OR REPLACE INTO addon_blob_saves (addon_id, key, owner_id, node_id) VALUES (?, ?, ?, ?);

-- name: GetAddonBlobSave :one
SELECT * FROM addon_blob_saves WHERE addon_id = ? AND key = ?;

-- name: DeleteAddonBlobSave :exec
DELETE FROM addon_blob_saves WHERE addon_id = ? AND key = ?;
