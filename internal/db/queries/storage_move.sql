-- The move of the managed storage to another one (1.10.0, migration 42).

-- name: GetOpenStorageMove :one
SELECT * FROM storage_move
WHERE state NOT IN ('cancelled', 'old_deleted', 'old_forgotten')
ORDER BY id DESC LIMIT 1;

-- name: GetLastStorageMove :one
SELECT * FROM storage_move ORDER BY id DESC LIMIT 1;

-- name: InsertStorageMove :one
INSERT INTO storage_move (state, source_kind, source_json, target_kind, target_json,
                          started_by, started_at, updated_at, total_objects, total_bytes)
VALUES ('copying', ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: SetStorageMoveState :execrows
-- Moves from one state to another only if the row is still in the state
-- read (the engine and a route never both win).
UPDATE storage_move SET state = sqlc.arg(state), reason = sqlc.arg(reason),
       reason_key = sqlc.arg(reason_key), updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND state = sqlc.arg(from_state);

-- name: SetStorageMoveProgress :exec
-- freeze_tries is not written here: only UnfreezeStorageMove counts a
-- freeze given up, and only SetStorageMoveStateAgain sets it back to 0, so
-- a progress written late by a stretch that is over never brings back a
-- count the administrator cleared.
UPDATE storage_move SET done_objects = ?, done_bytes = ?, total_objects = ?, total_bytes = ?,
       passes = ?, updated_at = ?
WHERE id = ?;

-- name: SetStorageMoveStateAgain :execrows
-- Resume and Retry: the administrator starts the move again, and the
-- freezes given up count from 0 again, in the same write as the state (a
-- restart just after reads 0, never the count that paused the move).
UPDATE storage_move SET state = sqlc.arg(state), reason = '', reason_key = '',
       freeze_tries = 0, updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND state = sqlc.arg(from_state);

-- name: UnfreezeStorageMove :execrows
-- A freeze given up: back to the catch-up, counted (counted = 1) or not
-- (0), in one write, only if the row is still freezing.
UPDATE storage_move SET state = 'catching_up', reason = '', reason_key = '',
       freeze_tries = freeze_tries + sqlc.arg(counted), updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND state = 'freezing';

-- name: SetStorageMoveSwitched :execrows
UPDATE storage_move SET state = 'switched', switched_at = sqlc.arg(now), updated_at = sqlc.arg(now),
       reason = '', reason_key = '', fence_name = sqlc.arg(fence_name)
WHERE id = sqlc.arg(id) AND state = 'freezing';

-- name: SetStorageMoveEnded :execrows
UPDATE storage_move SET state = sqlc.arg(state), ended_at = sqlc.arg(now), updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND state = sqlc.arg(from_state);

-- name: AcceptStorageMoveProblems :execrows
UPDATE storage_move SET problems_accepted = problems_count, updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND state = 'awaiting_approval' AND problems_count = sqlc.arg(seen);

-- name: SetStorageMoveReminded :exec
UPDATE storage_move SET reminded_at = ? WHERE id = ?;

-- name: AddStorageMoveOldErased :exec
UPDATE storage_move SET old_erased_keys = old_erased_keys + ?, updated_at = ? WHERE id = ?;

-- name: ResetStorageMoveOldErased :exec
-- Entering the erase (first time or after a restart): it starts again from
-- the top of the list, so the count starts again from 0.
UPDATE storage_move SET old_erased_keys = 0, updated_at = ? WHERE id = ?;

-- name: ForgetOpenStorageMoves :execrows
-- A restore: the moves of the restored database are forgotten. Run only
-- when sqlite_master has the table storage_move (an archive of 1.9.0 or
-- before has none).
UPDATE storage_move SET state = 'old_forgotten', ended_at = ?, updated_at = ?
WHERE state NOT IN ('cancelled', 'old_deleted', 'old_forgotten');

-- name: ClearStorageMoveKeys :exec
-- A restore, after ForgetOpenStorageMoves: every move is closed, no row
-- here is of use any more.
DELETE FROM storage_move_keys;

-- name: ClearStorageMoveProblems :exec
DELETE FROM storage_move_problems;

-- name: StorageMoveErasedSources :many
-- The old storages this database erased: a target among them may hold
-- our own orphans.
SELECT id, source_kind, source_json, ended_at FROM storage_move
WHERE state = 'old_deleted' ORDER BY id DESC;

-- name: InsertStorageMoveKey :exec
INSERT INTO storage_move_keys (move_id, object_key, size) VALUES (?, ?, ?)
ON CONFLICT (move_id, object_key) DO UPDATE SET size = excluded.size;

-- name: DeleteStorageMoveKey :exec
-- An object found short at the target by the listing pass: copied again.
DELETE FROM storage_move_keys WHERE move_id = ? AND object_key = ?;

-- name: ListStorageMoveKeys :many
SELECT object_key, size FROM storage_move_keys
WHERE move_id = sqlc.arg(move_id) AND object_key > sqlc.arg(after)
ORDER BY object_key LIMIT sqlc.arg(limit);

-- name: CountStorageMoveKeys :one
SELECT count(*) AS objects, coalesce(sum(size), 0) AS bytes FROM storage_move_keys WHERE move_id = ?;

-- name: DeleteStorageMoveKeysChunk :execrows
-- storage_move_keys is WITHOUT ROWID: chunks by key.
DELETE FROM storage_move_keys
WHERE storage_move_keys.move_id = sqlc.arg(move_id) AND storage_move_keys.object_key IN
    (SELECT c.object_key FROM storage_move_keys c WHERE c.move_id = sqlc.arg(move_id)
     ORDER BY c.object_key LIMIT sqlc.arg(limit));

-- The inventory and the catch-up: one query per table, each by its index
-- on object_key, by pages. A key already listed as a problem is neither
-- opened again nor counted as missing.

-- name: StorageMoveMissingNodes :many
SELECT n.object_key AS object_key, n.size AS size, coalesce(n.sha256, '') AS sha256
FROM nodes n
WHERE n.object_key IS NOT NULL AND n.object_key > CAST(sqlc.arg(after) AS TEXT)
  AND NOT EXISTS (SELECT 1 FROM storage_move_keys m
                  WHERE m.move_id = sqlc.arg(move_id) AND m.object_key = n.object_key)
  AND NOT EXISTS (SELECT 1 FROM storage_move_problems p
                  WHERE p.move_id = sqlc.arg(move_id) AND p.object_key = n.object_key)
ORDER BY n.object_key LIMIT sqlc.arg(limit);

-- name: StorageMoveMissingThumbnails :many
-- The thumbnails of the mounted spaces (mthumbs/) are not in the managed
-- storage: they never move.
SELECT t.object_key AS object_key
FROM thumbnails t
WHERE t.object_key > sqlc.arg(after) AND t.object_key NOT LIKE 'mthumbs/%'
  AND NOT EXISTS (SELECT 1 FROM storage_move_keys m
                  WHERE m.move_id = sqlc.arg(move_id) AND m.object_key = t.object_key)
  AND NOT EXISTS (SELECT 1 FROM storage_move_problems p
                  WHERE p.move_id = sqlc.arg(move_id) AND p.object_key = t.object_key)
ORDER BY t.object_key LIMIT sqlc.arg(limit);

-- name: StorageMoveMissingNodeEvents :many
-- size -1: no event of the key knows it (the CAST gives sqlc an int64).
SELECT e.object_key AS object_key, CAST(coalesce(max(e.size), -1) AS INTEGER) AS size
FROM node_events e
WHERE e.object_key IS NOT NULL AND e.object_key > CAST(sqlc.arg(after) AS TEXT)
  AND NOT EXISTS (SELECT 1 FROM storage_move_keys m
                  WHERE m.move_id = sqlc.arg(move_id) AND m.object_key = e.object_key)
  AND NOT EXISTS (SELECT 1 FROM storage_move_problems p
                  WHERE p.move_id = sqlc.arg(move_id) AND p.object_key = e.object_key)
GROUP BY e.object_key
ORDER BY e.object_key LIMIT sqlc.arg(limit);

-- name: StorageMoveMissingHistoryBlobs :many
SELECT b.object_key AS object_key, b.size AS size,
       coalesce((SELECT h.sha256 FROM node_history h
                 WHERE h.object_key = b.object_key AND h.sha256 IS NOT NULL LIMIT 1), '') AS sha256
FROM history_blobs b
WHERE b.object_key > sqlc.arg(after)
  AND NOT EXISTS (SELECT 1 FROM storage_move_keys m
                  WHERE m.move_id = sqlc.arg(move_id) AND m.object_key = b.object_key)
  AND NOT EXISTS (SELECT 1 FROM storage_move_problems p
                  WHERE p.move_id = sqlc.arg(move_id) AND p.object_key = b.object_key)
ORDER BY b.object_key LIMIT sqlc.arg(limit);

-- name: StorageMoveMissingAddonBlobs :many
SELECT a.object_key AS object_key, a.size AS size, a.sha256 AS sha256
FROM addon_blobs a
WHERE a.object_key > sqlc.arg(after)
  AND NOT EXISTS (SELECT 1 FROM storage_move_keys m
                  WHERE m.move_id = sqlc.arg(move_id) AND m.object_key = a.object_key)
  AND NOT EXISTS (SELECT 1 FROM storage_move_problems p
                  WHERE p.move_id = sqlc.arg(move_id) AND p.object_key = a.object_key)
ORDER BY a.object_key LIMIT sqlc.arg(limit);

-- name: StorageMoveMissingQueued :many
-- The keys announced before their object exists (upload_intents) or about
-- to be deleted (pending_blob_deletes): read in every pass, first in the
-- last pass under the freeze, and again in the switch transaction. A
-- compound SELECT rather than a derived table, which sqlc cannot read: the
-- same rows.
SELECT q.object_key AS object_key FROM upload_intents q
WHERE q.object_key > sqlc.arg(after) AND q.object_key NOT LIKE 'mthumbs/%'
  AND NOT EXISTS (SELECT 1 FROM storage_move_keys m
                  WHERE m.move_id = sqlc.arg(move_id) AND m.object_key = q.object_key)
  AND NOT EXISTS (SELECT 1 FROM storage_move_problems p
                  WHERE p.move_id = sqlc.arg(move_id) AND p.object_key = q.object_key)
UNION
SELECT d.object_key AS object_key FROM pending_blob_deletes d
WHERE d.object_key > sqlc.arg(after) AND d.object_key NOT LIKE 'mthumbs/%'
  AND NOT EXISTS (SELECT 1 FROM storage_move_keys m
                  WHERE m.move_id = sqlc.arg(move_id) AND m.object_key = d.object_key)
  AND NOT EXISTS (SELECT 1 FROM storage_move_problems p
                  WHERE p.move_id = sqlc.arg(move_id) AND p.object_key = d.object_key)
ORDER BY 1 LIMIT sqlc.arg(limit);

-- name: StorageMoveTotals :one
-- The first inventory's totals, as the copy counts them: each key once,
-- though a key may be in several tables (a file's content in nodes and
-- node_events, an old version in history_blobs and node_events), and its
-- size once, the largest a table gives (thumbnails give none: their bytes
-- are counted at copy).
SELECT count(*) AS objects, CAST(coalesce(sum(k.size), 0) AS INTEGER) AS bytes FROM (
    SELECT u.object_key, max(u.size) AS size FROM (
        SELECT object_key, size FROM nodes WHERE object_key IS NOT NULL
        UNION ALL SELECT object_key, CAST(NULL AS INTEGER) FROM thumbnails WHERE object_key NOT LIKE 'mthumbs/%'
        UNION ALL SELECT object_key, size FROM node_events WHERE object_key IS NOT NULL
        UNION ALL SELECT object_key, size FROM history_blobs
        UNION ALL SELECT object_key, size FROM addon_blobs) u
    GROUP BY u.object_key) k;

-- name: StorageMoveUnnamedKeys :many
-- After the switch: the keys copied that nothing names or announces any more.
SELECT m.object_key FROM storage_move_keys m
WHERE m.move_id = sqlc.arg(move_id) AND m.object_key > sqlc.arg(after)
  AND NOT EXISTS (SELECT 1 FROM nodes n WHERE n.object_key = m.object_key)
  AND NOT EXISTS (SELECT 1 FROM thumbnails t WHERE t.object_key = m.object_key)
  AND NOT EXISTS (SELECT 1 FROM node_events e WHERE e.object_key = m.object_key)
  AND NOT EXISTS (SELECT 1 FROM history_blobs b WHERE b.object_key = m.object_key)
  AND NOT EXISTS (SELECT 1 FROM addon_blobs a WHERE a.object_key = m.object_key)
  AND NOT EXISTS (SELECT 1 FROM upload_intents i WHERE i.object_key = m.object_key)
  AND NOT EXISTS (SELECT 1 FROM pending_blob_deletes p WHERE p.object_key = m.object_key)
ORDER BY m.object_key LIMIT sqlc.arg(limit);

-- name: InsertStorageMoveProblem :execrows
INSERT INTO storage_move_problems (move_id, object_key, kind, found_at)
VALUES (sqlc.arg(move_id), sqlc.arg(object_key), sqlc.arg(kind), sqlc.arg(now))
ON CONFLICT (move_id, object_key) DO NOTHING;

-- name: AddStorageMoveProblem :exec
-- Called in the same transaction, only when InsertStorageMoveProblem
-- returned 1: a key already listed never counts twice.
UPDATE storage_move SET problems_count = problems_count + 1, updated_at = ? WHERE id = ?;

-- name: ListStorageMoveProblems :many
-- With the name of what holds the key (the API words it); '' when nothing
-- of that kind holds it (a NULL would not scan into a string; the CAST
-- gives sqlc a string).
SELECT p.object_key, p.kind,
       CAST(coalesce((SELECT n.name FROM nodes n WHERE n.object_key = p.object_key LIMIT 1), '') AS TEXT) AS node_name,
       CAST(coalesce((SELECT n.name FROM thumbnails t JOIN nodes n ON n.id = t.node_id WHERE t.object_key = p.object_key LIMIT 1), '') AS TEXT) AS thumb_of,
       CAST(coalesce((SELECT n.name FROM history_blobs b JOIN nodes n ON n.id = b.node_id WHERE b.object_key = p.object_key LIMIT 1), '') AS TEXT) AS version_of,
       CAST(coalesce((SELECT a.addon_id FROM addon_blobs a WHERE a.object_key = p.object_key), '') AS TEXT) AS addon_id
FROM storage_move_problems p
WHERE p.move_id = sqlc.arg(move_id) AND p.object_key > sqlc.arg(after)
ORDER BY p.object_key LIMIT sqlc.arg(limit);

-- name: LargestStorageObject :one
-- The largest object the database knows, with the name of its file (empty for
-- a component's object). No row: no object at all.
SELECT CAST(size AS INTEGER) AS size, CAST(name AS TEXT) AS name FROM (
    SELECT size, name FROM nodes WHERE object_key IS NOT NULL AND size IS NOT NULL
    UNION ALL SELECT b.size, coalesce(n.name, '') FROM history_blobs b LEFT JOIN nodes n ON n.id = b.node_id
    UNION ALL SELECT size, '' FROM addon_blobs)
ORDER BY size DESC LIMIT 1;

-- name: StorageObjectName :one
-- The name of the file whose object is object_key; no row when no node
-- holds it (an old version, a thumbnail, a component's object).
SELECT name FROM nodes WHERE object_key = ? LIMIT 1;
