-- "Replace" at upload in a space whose history records (owner's decision,
-- 2026-11-19): the new content goes into the same node, so it keeps its id,
-- favorites, links, access entries and place. The triggers of 00027 keep
-- the old content as an old version (history_blobs, a "content" line).

-- SpaceRecordsHistory is 1 when the history records the managed space.
-- A mounted space never records, even with a row.
-- name: SpaceRecordsHistory :one
SELECT CAST(EXISTS (
    SELECT 1 FROM history_spaces h JOIN spaces s ON s.id = h.space_id
    WHERE h.space_id = ? AND h.recording = 1 AND s.type = 'managed'
) AS INTEGER) AS recording;

-- DropPreviewJob forgets a queued preview of a file whose content is
-- replaced: nodes_preview_change queues it again when the new content needs
-- one (an image), and a worker holding the old job throws its result away.
-- name: DropPreviewJob :exec
DELETE FROM preview_jobs WHERE node_id = ?;

-- ReplaceNodeContent gives a live file a new content. The triggers do the
-- rest: the old object into history_blobs, the history line, the change
-- feed, the addon thumbnails, the digest and the preview queue. RETURNING
-- shows the row before those triggers: read it again after.
-- name: ReplaceNodeContent :one
UPDATE nodes
SET object_key = ?, size = ?, mime = ?, sha256 = ?, updated_at = ?, thumb_state = ?
WHERE id = ? AND is_dir = 0 AND deleted_at IS NULL
RETURNING id;

-- SetReplacedSHA256 writes the digest of the new content back when
-- nodes_sha256_change cleared it: the same content sent again has the same
-- digest, which the trigger takes for a stale one.
-- name: SetReplacedSHA256 :exec
UPDATE nodes SET sha256 = ? WHERE id = ? AND sha256 IS NULL;
