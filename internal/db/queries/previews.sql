-- Previews (migration 00010): the worker's queue and the thumbnails.

-- ResetPreviewJobs frees the jobs a stopped Orrby held (one Orrby per
-- database: at start, none is running).
-- name: ResetPreviewJobs :exec
UPDATE preview_jobs SET running = 0 WHERE running = 1;

-- ClaimPreviewJob takes the oldest due job of the next owner after
-- 'after' (the owner of the last job taken), or of the first owner when
-- none comes after: one job per owner in turn. A not_before further than
-- latest is due too: the clock went back since it was set, and the job must
-- not wait for a date that may be years away.
-- A job of a deleted team space waits: restored, it runs; purged, it goes
-- with the space (#272).
-- name: ClaimPreviewJob :one
UPDATE preview_jobs SET running = 1, attempts = attempts + 1
WHERE id = COALESCE(
    (SELECT j.id FROM preview_jobs j
     WHERE j.running = 0 AND (j.not_before <= sqlc.arg(now) OR j.not_before > sqlc.arg(latest))
         AND NOT EXISTS (SELECT 1 FROM nodes n JOIN spaces sp ON sp.id = n.space_id
             WHERE n.id = j.node_id AND sp.deleted_at IS NOT NULL)
         AND j.owner > sqlc.arg(after)
     ORDER BY j.owner, j.id LIMIT 1),
    (SELECT j.id FROM preview_jobs j
     WHERE j.running = 0 AND (j.not_before <= sqlc.arg(now) OR j.not_before > sqlc.arg(latest))
         AND NOT EXISTS (SELECT 1 FROM nodes n JOIN spaces sp ON sp.id = n.space_id
             WHERE n.id = j.node_id AND sp.deleted_at IS NOT NULL)
     ORDER BY j.owner, j.id LIMIT 1)
)
RETURNING *;

-- FinishPreviewJob removes a job; 0 rows when it is gone or was replaced
-- (its file changed or was deleted meanwhile).
-- name: FinishPreviewJob :execrows
DELETE FROM preview_jobs WHERE id = ?;

-- DelayPreviewJob hands a job back for later.
-- name: DelayPreviewJob :execrows
UPDATE preview_jobs SET running = 0, not_before = ?, attempts = ? WHERE id = ?;

-- name: CountPreviewJobs :one
SELECT count(*) FROM preview_jobs;

-- SetNodePreview records what the worker found: the type read from the
-- content and the thumbnail state.
-- name: SetNodePreview :exec
UPDATE nodes SET mime = ?, thumb_state = ? WHERE id = ?;

-- name: ListThumbnails :many
SELECT * FROM thumbnails WHERE node_id = ? ORDER BY size;

-- DeleteThumbnails removes a file's thumbnails; the trigger queues their
-- objects for delete.
-- name: DeleteThumbnails :exec
DELETE FROM thumbnails WHERE node_id = ?;

-- name: InsertThumbnail :exec
INSERT INTO thumbnails (node_id, size, object_key, content_type) VALUES (?, ?, ?, ?);

-- PickThumbnail returns the largest thumbnail of a file not larger than
-- size: the 256 one when 1024 is asked of an image too small to have one.
-- name: PickThumbnail :one
SELECT * FROM thumbnails WHERE node_id = ? AND size <= ? ORDER BY size DESC LIMIT 1;

-- Thumbnails made by an addon (made_by, migration 00023): a video poster.

-- DeleteCoreThumbnails removes the thumbnails Orrby made of a file, and
-- leaves those of addons: the preview worker of a file it makes none of (a
-- video in a mounted space) must not drop a poster.
-- name: DeleteCoreThumbnails :exec
DELETE FROM thumbnails WHERE node_id = ? AND made_by IS NULL;

-- name: CountAddonThumbnails :one
SELECT count(*) FROM thumbnails WHERE node_id = ? AND made_by IS NOT NULL;

-- name: CountCoreThumbnails :one
SELECT count(*) FROM thumbnails WHERE node_id = ? AND made_by IS NULL;

-- name: ListAddonThumbnailKeys :many
SELECT object_key FROM thumbnails WHERE node_id = ? AND made_by = ?;

-- DeleteAddonThumbnails removes what one addon made of a file; the trigger
-- queues their objects for delete.
-- name: DeleteAddonThumbnails :exec
DELETE FROM thumbnails WHERE node_id = ? AND made_by = ?;

-- name: InsertAddonThumbnail :exec
INSERT INTO thumbnails (node_id, size, object_key, content_type, made_by) VALUES (?, ?, ?, ?, ?);

-- name: SetThumbReady :exec
UPDATE nodes SET thumb_state = 'ready' WHERE id = ?;
