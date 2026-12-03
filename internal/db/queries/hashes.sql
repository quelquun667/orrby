-- Content hashes (v0.2): the queue of the background worker
-- (internal/api/hashes.go). The rows come from the triggers of 00024 and
-- from QueueHashCandidates.

-- ResetHashJobs frees the jobs a stopped Orrby held (one Orrby per
-- database).
-- name: ResetHashJobs :exec
UPDATE hash_jobs SET running = 0 WHERE running = 1;

-- ClaimHashJob takes the due job that waited longest.
-- name: ClaimHashJob :one
UPDATE hash_jobs SET running = 1, attempts = attempts + 1
WHERE node_id = (
    SELECT j.node_id FROM hash_jobs j
    WHERE j.running = 0 AND j.not_before <= sqlc.arg(now)
        -- A deleted team space waits: restored, its jobs run; purged, they go.
        AND NOT EXISTS (SELECT 1 FROM nodes n JOIN spaces sp ON sp.id = n.space_id
            WHERE n.id = j.node_id AND sp.deleted_at IS NOT NULL)
    ORDER BY j.not_before, j.node_id
    LIMIT 1)
RETURNING node_id, attempts;

-- DelayHashJob hands a job back for later.
-- name: DelayHashJob :exec
UPDATE hash_jobs SET running = 0, not_before = ?, attempts = ? WHERE node_id = ?;

-- name: FinishHashJob :exec
DELETE FROM hash_jobs WHERE node_id = ?;

-- SizeShared tells whether another live file of the space has this size:
-- a file is worth hashing only then.
-- name: SizeShared :one
SELECT CAST(EXISTS (
    SELECT 1 FROM nodes
    WHERE space_id = sqlc.arg(space_id) AND size = sqlc.arg(size) AND is_dir = 0 AND deleted_at IS NULL
        AND id <> sqlc.arg(id)) AS INTEGER) AS shared;

-- StampNodeHash records the hash of a file, only while it still is the
-- content that was read: same size, same object, same times on the disk,
-- live and not hashed meanwhile. 0 rows: it changed during the read.
-- name: StampNodeHash :execrows
UPDATE nodes SET sha256 = sqlc.arg(sha256)
WHERE id = sqlc.arg(id) AND sha256 IS NULL AND deleted_at IS NULL AND size = sqlc.arg(size)
    AND object_key IS sqlc.narg(object_key) AND fs_mtime_ns IS sqlc.narg(fs_mtime_ns)
    AND fs_ctime_ns IS sqlc.narg(fs_ctime_ns);

-- QueueHashCandidates queues the files of a space that are worth hashing
-- and are not queued yet (the Storage page, when it shows duplicates): live
-- files of at least one byte, without a hash, whose size another live file
-- of the space has.
-- name: QueueHashCandidates :execrows
INSERT OR IGNORE INTO hash_jobs (node_id)
SELECT n.id FROM nodes n
WHERE n.space_id = sqlc.arg(space_id) AND n.is_dir = 0 AND n.deleted_at IS NULL AND n.size > 0
    AND n.sha256 IS NULL
    AND EXISTS (
        SELECT 1 FROM nodes o
        WHERE o.space_id = n.space_id AND o.size = n.size AND o.is_dir = 0 AND o.deleted_at IS NULL
            AND o.id <> n.id);

-- CountHashJobsInSpace is how many live files of a space wait for their
-- hash (the progress the Storage page shows).
-- name: CountHashJobsInSpace :one
SELECT count(*) FROM hash_jobs j JOIN nodes n ON n.id = j.node_id
WHERE n.space_id = ? AND n.deleted_at IS NULL;
