-- The encryption of the files of the managed S3 storage (1.12.0): the one
-- row of files_crypt, the keys a pass has handled, its problems, and the
-- objects it is promoting.

-- name: GetFilesCrypt :one
SELECT * FROM files_crypt WHERE id = 1;

-- name: SetFilesCryptKey :execrows
-- A key made for an activation, or forgotten (''): only in state off. A
-- new key has never been given out.
UPDATE files_crypt SET key_id = sqlc.arg(key_id), recovery_shown_at = NULL, updated_at = sqlc.arg(now)
WHERE id = 1 AND state = 'off';

-- name: SetFilesCryptRecoveryShown :exec
UPDATE files_crypt SET updated_at = sqlc.arg(now), recovery_shown_at = sqlc.arg(now) WHERE id = 1;

-- name: StartFilesCryptPass :execrows
-- A new pass: a new pass_id, its counters at 0. The trigger
-- files_crypt_state_steps refuses a step the machine does not have.
UPDATE files_crypt SET state = sqlc.arg(to), pass_id = pass_id + 1, paused = 0, pause_reason = '',
    updated_at = sqlc.arg(now), started_at = sqlc.arg(now), finished_at = NULL,
    objects_total = 0, bytes_total = 0, objects_done = 0, bytes_done = 0, problems_count = 0,
    versions_removed = 0, versions_kept = 0
WHERE id = 1 AND state = sqlc.arg(from);

-- name: SetFilesCryptTotals :exec
-- The first inventory's totals.
UPDATE files_crypt SET objects_total = sqlc.arg(objects_total), bytes_total = sqlc.arg(bytes_total) WHERE id = 1;

-- name: SetFilesCryptProgress :exec
-- A file written while the pass runs is encrypted as it arrives, but the pass
-- still counts it when it reaches it: the totals follow, so that done never
-- passes total.
UPDATE files_crypt SET objects_done = sqlc.arg(objects_done), bytes_done = sqlc.arg(bytes_done),
    objects_total = max(objects_total, sqlc.arg(objects_done)), bytes_total = max(bytes_total, sqlc.arg(bytes_done)),
    versions_removed = sqlc.arg(versions_removed), versions_kept = sqlc.arg(versions_kept), updated_at = sqlc.arg(now)
WHERE id = 1;

-- name: PauseFilesCrypt :execrows
UPDATE files_crypt SET paused = 1, pause_reason = sqlc.arg(reason)
WHERE id = 1 AND state IN ('encrypting', 'decrypting');

-- name: ResumeFilesCrypt :execrows
UPDATE files_crypt SET paused = 0, pause_reason = '' WHERE id = 1 AND paused = 1;

-- name: FinishFilesCryptPass :execrows
-- The end of a pass (or the restore to the local disk): towards off, the
-- key is forgotten in the same statement.
UPDATE files_crypt SET state = sqlc.arg(to), updated_at = sqlc.arg(now), finished_at = sqlc.arg(now),
    paused = 0, pause_reason = '',
    key_id = CASE WHEN sqlc.arg(to) = 'off' THEN '' ELSE key_id END
WHERE id = 1 AND state = sqlc.arg(from) AND pass_id = sqlc.arg(pass_id);

-- name: FinishFilesCryptPassUnpaused :execrows
-- The engine's end of a pass: as FinishFilesCryptPass, but a pause written
-- since the engine read the row is kept (the row stays in its pass).
UPDATE files_crypt SET state = sqlc.arg(to), updated_at = sqlc.arg(now), finished_at = sqlc.arg(now),
    paused = 0, pause_reason = '',
    key_id = CASE WHEN sqlc.arg(to) = 'off' THEN '' ELSE key_id END
WHERE id = 1 AND state = sqlc.arg(from) AND pass_id = sqlc.arg(pass_id) AND paused = 0;

-- name: InsertFilesCryptKey :exec
INSERT INTO files_crypt_keys (pass_id, object_key, size) VALUES (?, ?, ?)
ON CONFLICT (pass_id, object_key) DO UPDATE SET size = excluded.size;

-- name: InsertFilesCryptProblem :execrows
INSERT INTO files_crypt_problems (pass_id, object_key, kind, found_at)
VALUES (sqlc.arg(pass_id), sqlc.arg(object_key), sqlc.arg(kind), sqlc.arg(now))
ON CONFLICT (pass_id, object_key) DO NOTHING;

-- name: AddFilesCryptProblem :exec
-- Called in the same transaction, only when InsertFilesCryptProblem
-- returned 1: a key already listed never counts twice.
UPDATE files_crypt SET problems_count = problems_count + 1, updated_at = sqlc.arg(now) WHERE id = 1;

-- name: DeleteFilesCryptProblemsOfKinds :execrows
-- "Retry": the blocking problems of the pass are forgotten; the caller
-- takes their number off problems_count (DecFilesCryptProblems) in the
-- same transaction.
DELETE FROM files_crypt_problems WHERE pass_id = ? AND kind IN ('mismatch', 'read_failed');

-- name: DecFilesCryptProblems :exec
UPDATE files_crypt SET problems_count = max(problems_count - sqlc.arg(n), 0) WHERE id = 1;

-- name: CountFilesCryptBlocking :one
-- The problems that stop the end of a pass.
SELECT count(*) FROM files_crypt_problems WHERE pass_id = ? AND kind IN ('mismatch', 'read_failed');

-- name: ListFilesCryptProblems :many
-- With the name of what holds the key, as ListStorageMoveProblems.
SELECT p.object_key, p.kind,
       CAST(coalesce((SELECT n.name FROM nodes n WHERE n.object_key = p.object_key LIMIT 1), '') AS TEXT) AS node_name,
       CAST(coalesce((SELECT n.name FROM thumbnails t JOIN nodes n ON n.id = t.node_id WHERE t.object_key = p.object_key LIMIT 1), '') AS TEXT) AS thumb_of,
       CAST(coalesce((SELECT n.name FROM history_blobs b JOIN nodes n ON n.id = b.node_id WHERE b.object_key = p.object_key LIMIT 1), '') AS TEXT) AS version_of,
       CAST(coalesce((SELECT a.addon_id FROM addon_blobs a WHERE a.object_key = p.object_key), '') AS TEXT) AS addon_id
FROM files_crypt_problems p
WHERE p.pass_id = sqlc.arg(pass_id) AND p.object_key > sqlc.arg(after)
ORDER BY p.object_key LIMIT sqlc.arg(limit);

-- name: ClearFilesCryptKeysChunk :execrows
-- The rows of the passes before pass_id, by chunks (WITHOUT ROWID: by key).
DELETE FROM files_crypt_keys
WHERE (files_crypt_keys.pass_id, files_crypt_keys.object_key) IN
    (SELECT c.pass_id, c.object_key FROM files_crypt_keys c WHERE c.pass_id < sqlc.arg(pass_id)
     ORDER BY c.pass_id, c.object_key LIMIT sqlc.arg(limit));

-- name: ClearFilesCryptProblemsChunk :execrows
-- The same for files_crypt_problems (a statement deletes from one table).
DELETE FROM files_crypt_problems
WHERE (files_crypt_problems.pass_id, files_crypt_problems.object_key) IN
    (SELECT c.pass_id, c.object_key FROM files_crypt_problems c WHERE c.pass_id < sqlc.arg(pass_id)
     ORDER BY c.pass_id, c.object_key LIMIT sqlc.arg(limit));

-- name: InsertFilesCryptInflight :exec
-- Written before PromoteTemp: Boot finishes the promotion after a crash.
INSERT INTO files_crypt_inflight (pass_id, object_key, old_version, temp_version) VALUES (?, ?, ?, ?)
ON CONFLICT (pass_id, object_key) DO UPDATE SET old_version = excluded.old_version, temp_version = excluded.temp_version;

-- name: ListFilesCryptInflight :many
SELECT pass_id, object_key, old_version, temp_version FROM files_crypt_inflight ORDER BY pass_id, object_key;

-- name: DeleteFilesCryptInflight :exec
DELETE FROM files_crypt_inflight WHERE pass_id = ? AND object_key = ?;

-- name: FilesCryptKeyAnnounced :one
-- An announced key whose object is not there yet is not missing: an upload
-- intent, or a pending delete (a preview queued before its Put, or an
-- object deleted whose row is not gone yet; V4 point 4).
SELECT EXISTS (SELECT 1 FROM upload_intents i WHERE i.object_key = sqlc.arg(key)
    UNION ALL SELECT 1 FROM pending_blob_deletes d WHERE d.object_key = sqlc.arg(key)) AS announced;

-- name: ListFilesCryptMissingProblems :many
-- The last round under the freeze takes them again.
SELECT object_key FROM files_crypt_problems
WHERE pass_id = sqlc.arg(pass_id) AND kind = 'missing' AND object_key > sqlc.arg(after)
ORDER BY object_key LIMIT sqlc.arg(limit);

-- name: DeleteFilesCryptProblem :execrows
-- One key of the pass; when it returns 1, DecFilesCryptProblems(1) in the
-- same transaction.
DELETE FROM files_crypt_problems WHERE pass_id = ? AND object_key = ?;

-- The inventory and the catch-up: the six queries of the storage move,
-- with this pass's tables. A key handled or listed as a problem in this
-- pass is not read again.

-- name: FilesCryptMissingNodes :many
SELECT n.object_key AS object_key, n.size AS size, coalesce(n.sha256, '') AS sha256
FROM nodes n
WHERE n.object_key IS NOT NULL AND n.object_key > CAST(sqlc.arg(after) AS TEXT)
  AND NOT EXISTS (SELECT 1 FROM files_crypt_keys m
                  WHERE m.pass_id = sqlc.arg(pass_id) AND m.object_key = n.object_key)
  AND NOT EXISTS (SELECT 1 FROM files_crypt_problems p
                  WHERE p.pass_id = sqlc.arg(pass_id) AND p.object_key = n.object_key)
ORDER BY n.object_key LIMIT sqlc.arg(limit);

-- name: FilesCryptMissingThumbnails :many
-- The thumbnails of the mounted spaces (mthumbs/) are not in the managed
-- storage: they are never encrypted (R1).
SELECT t.object_key AS object_key
FROM thumbnails t
WHERE t.object_key > sqlc.arg(after) AND t.object_key NOT LIKE 'mthumbs/%'
  AND NOT EXISTS (SELECT 1 FROM files_crypt_keys m
                  WHERE m.pass_id = sqlc.arg(pass_id) AND m.object_key = t.object_key)
  AND NOT EXISTS (SELECT 1 FROM files_crypt_problems p
                  WHERE p.pass_id = sqlc.arg(pass_id) AND p.object_key = t.object_key)
ORDER BY t.object_key LIMIT sqlc.arg(limit);

-- name: FilesCryptMissingNodeEvents :many
-- size -1: no event of the key knows it (the CAST gives sqlc an int64).
SELECT e.object_key AS object_key, CAST(coalesce(max(e.size), -1) AS INTEGER) AS size
FROM node_events e
WHERE e.object_key IS NOT NULL AND e.object_key > CAST(sqlc.arg(after) AS TEXT)
  AND NOT EXISTS (SELECT 1 FROM files_crypt_keys m
                  WHERE m.pass_id = sqlc.arg(pass_id) AND m.object_key = e.object_key)
  AND NOT EXISTS (SELECT 1 FROM files_crypt_problems p
                  WHERE p.pass_id = sqlc.arg(pass_id) AND p.object_key = e.object_key)
GROUP BY e.object_key
ORDER BY e.object_key LIMIT sqlc.arg(limit);

-- name: FilesCryptMissingHistoryBlobs :many
SELECT b.object_key AS object_key, b.size AS size,
       coalesce((SELECT h.sha256 FROM node_history h
                 WHERE h.object_key = b.object_key AND h.sha256 IS NOT NULL LIMIT 1), '') AS sha256
FROM history_blobs b
WHERE b.object_key > sqlc.arg(after)
  AND NOT EXISTS (SELECT 1 FROM files_crypt_keys m
                  WHERE m.pass_id = sqlc.arg(pass_id) AND m.object_key = b.object_key)
  AND NOT EXISTS (SELECT 1 FROM files_crypt_problems p
                  WHERE p.pass_id = sqlc.arg(pass_id) AND p.object_key = b.object_key)
ORDER BY b.object_key LIMIT sqlc.arg(limit);

-- name: FilesCryptMissingAddonBlobs :many
SELECT a.object_key AS object_key, a.size AS size, a.sha256 AS sha256
FROM addon_blobs a
WHERE a.object_key > sqlc.arg(after)
  AND NOT EXISTS (SELECT 1 FROM files_crypt_keys m
                  WHERE m.pass_id = sqlc.arg(pass_id) AND m.object_key = a.object_key)
  AND NOT EXISTS (SELECT 1 FROM files_crypt_problems p
                  WHERE p.pass_id = sqlc.arg(pass_id) AND p.object_key = a.object_key)
ORDER BY a.object_key LIMIT sqlc.arg(limit);

-- name: FilesCryptMissingQueued :many
-- The keys announced before their object exists (upload_intents) or about
-- to be deleted (pending_blob_deletes): read in every inventory round, and
-- in the last round under the freeze. A
-- compound SELECT rather than a derived table, which sqlc cannot read: the
-- same rows.
SELECT q.object_key AS object_key FROM upload_intents q
WHERE q.object_key > sqlc.arg(after) AND q.object_key NOT LIKE 'mthumbs/%'
  AND NOT EXISTS (SELECT 1 FROM files_crypt_keys m
                  WHERE m.pass_id = sqlc.arg(pass_id) AND m.object_key = q.object_key)
  AND NOT EXISTS (SELECT 1 FROM files_crypt_problems p
                  WHERE p.pass_id = sqlc.arg(pass_id) AND p.object_key = q.object_key)
UNION
SELECT d.object_key AS object_key FROM pending_blob_deletes d
WHERE d.object_key > sqlc.arg(after) AND d.object_key NOT LIKE 'mthumbs/%'
  AND NOT EXISTS (SELECT 1 FROM files_crypt_keys m
                  WHERE m.pass_id = sqlc.arg(pass_id) AND m.object_key = d.object_key)
  AND NOT EXISTS (SELECT 1 FROM files_crypt_problems p
                  WHERE p.pass_id = sqlc.arg(pass_id) AND p.object_key = d.object_key)
ORDER BY 1 LIMIT sqlc.arg(limit);
