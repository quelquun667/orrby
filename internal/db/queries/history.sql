-- Version history (issue #201): the queries of internal/history. The lines
-- are written by the triggers of migration 00027; these read them, start
-- and stop the recording, and purge. Each query names the work it serves:
-- B1 (rebuilding, versions, activity), B2 (restore, purge, cap, erase).
-- Dates are Unix seconds. A node's state at T is its last line with
-- at <= T (order: id); a node whose last line is "gone", or that has no
-- line at or before T, was not there.

-- HistorySettings returns the settings Enable kept (sql.ErrNoRows: the
-- history was never enabled). B2 (purge, a core task).
-- name: HistorySettings :one
SELECT * FROM history_settings WHERE id = 1;

-- HistorySetSettings keeps the settings, at each Enable. B2.
-- name: HistorySetSettings :exec
INSERT INTO history_settings (id, retention_seconds, unquoted_max_bytes)
VALUES (1, sqlc.arg(retention_seconds), sqlc.arg(unquoted_max_bytes))
ON CONFLICT (id) DO UPDATE SET retention_seconds = excluded.retention_seconds,
                               unquoted_max_bytes = excluded.unquoted_max_bytes;

-- HistorySpace returns the history of one space: no row for a space the
-- history never followed (a mounted space). B1, B2.
-- name: HistorySpace :one
SELECT * FROM history_spaces WHERE space_id = ?;

-- HistorySpaces lists the spaces the history follows or followed. B2
-- (purge, usage).
-- name: HistorySpaces :many
SELECT * FROM history_spaces ORDER BY space_id;

-- HistoryManagedSpaceIDs lists the spaces Enable starts: the managed ones,
-- never a mounted one. B2.
-- name: HistoryManagedSpaceIDs :many
SELECT id FROM spaces WHERE type = 'managed' ORDER BY id;

-- HistoryStartSpace starts recording a space, with its floor at the date
-- given; it changes nothing for a space already recording, and answers 0
-- rows then (Enable called again only applies its settings). Started (1
-- row), the caller writes the baseline in the same transaction. A space
-- started again after Disable gets the new floor: what changed while it was
-- off is unknown, and the trigger history_spaces_restart writes a "gone"
-- line at the floor for each node deleted for good meanwhile, and the
-- next purge compacts it from the beginning (compacted_at 0): the lines
-- before the old floor are no longer the state at the new one. B2.
-- name: HistoryStartSpace :execrows
INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (sqlc.arg(space_id), 1, sqlc.arg(floor_at))
ON CONFLICT (space_id) DO UPDATE SET recording = 1, floor_at = excluded.floor_at, compacted_at = 0
WHERE history_spaces.recording = 0;

-- HistoryBaseline writes the starting state of a space: one "baseline"
-- line per node (in the trash too), dated at. B2.
-- name: HistoryBaseline :execrows
INSERT INTO node_history (node_id, space_id, at, kind, parent_id, name, is_dir, size, mime, object_key, sha256,
                          created_at, modified_at, trashed, narrowed)
SELECT n.id, n.space_id, sqlc.arg(at), 'baseline', n.parent_id, n.name, n.is_dir, n.size, n.mime, n.object_key,
       n.sha256, n.created_at, n.updated_at, n.deleted_at IS NOT NULL,
       n.inherit_acl = 0 OR n.hidden_without_access = 1
FROM nodes n WHERE n.space_id = sqlc.arg(space_id);

-- HistoryStopRecording stops every space (Disable): the lines stay and keep
-- ageing. B2.
-- name: HistoryStopRecording :exec
UPDATE history_spaces SET recording = 0;

-- HistoryAdvanceFloor moves the floor of a space forward, never back: the
-- purge only ever cuts the oldest end, so the timeline has no hole. B2.
-- name: HistoryAdvanceFloor :exec
UPDATE history_spaces SET floor_at = max(floor_at, CAST(sqlc.arg(floor_at) AS INTEGER)) WHERE space_id = sqlc.arg(space_id);

-- HistorySetCompacted records that the lines of a space before at are
-- compacted, once HistoryCompact answered less than a chunk; from_at is the
-- compacted_at the compaction started from: lowered or reset meanwhile, it
-- stays. B2.
-- name: HistorySetCompacted :exec
UPDATE history_spaces SET compacted_at = sqlc.arg(compacted_at)
WHERE space_id = sqlc.arg(space_id) AND compacted_at = sqlc.arg(from_at);

-- HistoryRecompactFrom lowers the start of the next compaction of a space
-- to at: an old content released at `at` is forgotten, and the lines that
-- named it (kept by HistoryCompact while it was kept) are judged again;
-- the node's line at `at` puts it among the candidates. B2.
-- name: HistoryRecompactFrom :exec
UPDATE history_spaces SET compacted_at = min(compacted_at, CAST(sqlc.arg(at) AS INTEGER)) WHERE space_id = sqlc.arg(space_id);

-- HistoryChildrenAt rebuilds a folder at a date: the items whose last line
-- at or before it has the folder as parent, neither trashed nor gone,
-- folders first, then by name. B1.
-- name: HistoryChildrenAt :many
WITH cand AS (
    SELECT DISTINCT c.node_id FROM node_history c
    WHERE c.space_id = sqlc.arg(space_id) AND c.parent_id = sqlc.arg(parent_id) AND c.at <= sqlc.arg(at)
)
SELECT h.* FROM cand
JOIN node_history h ON h.id = (SELECT x.id FROM node_history x
                               WHERE x.node_id = cand.node_id AND x.at <= sqlc.arg(at)
                               ORDER BY x.id DESC LIMIT 1)
WHERE h.parent_id = sqlc.arg(parent_id) AND h.trashed = 0 AND h.kind <> 'gone'
ORDER BY h.is_dir DESC, h.name, h.node_id;

-- HistoryRootAt is HistoryChildrenAt for the root of a space. B1.
-- name: HistoryRootAt :many
WITH cand AS (
    SELECT DISTINCT c.node_id FROM node_history c
    WHERE c.space_id = sqlc.arg(space_id) AND c.parent_id IS NULL AND c.at <= sqlc.arg(at)
)
SELECT h.* FROM cand
JOIN node_history h ON h.id = (SELECT x.id FROM node_history x
                               WHERE x.node_id = cand.node_id AND x.at <= sqlc.arg(at)
                               ORDER BY x.id DESC LIMIT 1)
WHERE h.parent_id IS NULL AND h.trashed = 0 AND h.kind <> 'gone'
ORDER BY h.is_dir DESC, h.name, h.node_id;

-- HistoryNodeAt returns the state of one node at a date (sql.ErrNoRows:
-- it did not exist yet, or the history did not know it). The caller reads
-- kind "gone" and trashed. B1 (the folder itself, its path, one level at a
-- time), B2.
-- name: HistoryNodeAt :one
SELECT * FROM node_history WHERE node_id = sqlc.arg(node_id) AND at <= sqlc.arg(at) ORDER BY id DESC LIMIT 1;

-- HistorySpaceAt returns the state of every node of a space at a date, in
-- the trash too, but not the gone ones: the tree of a restore, built in Go.
-- B2 (Restore), B1 if needed.
-- name: HistorySpaceAt :many
SELECT h.* FROM node_history h
JOIN (SELECT max(m.id) AS id FROM node_history m
      WHERE m.space_id = sqlc.arg(space_id) AND m.at <= sqlc.arg(at) GROUP BY m.node_id) last ON last.id = h.id
WHERE h.kind <> 'gone'
ORDER BY h.id;

-- HistoryNodeLines lists every line of a node, oldest first, each with
-- `kept`: its object is still stored, because a node names it (the current
-- version, or a copy) or history_blobs keeps it. The versions are the
-- lines whose object differs from the line before; a version lasts until
-- the next one. B1 (Versions), B2 (RestoreVersion).
-- name: HistoryNodeLines :many
SELECT h.*,
    CAST(h.object_key IS NOT NULL
         AND (EXISTS (SELECT 1 FROM history_blobs b WHERE b.object_key = h.object_key)
              OR EXISTS (SELECT 1 FROM nodes n WHERE n.object_key = h.object_key)) AS INTEGER) AS kept
FROM node_history h WHERE h.node_id = sqlc.arg(node_id) ORDER BY h.id;

-- HistoryLine returns one line of a node (a version id), with `kept` as in
-- HistoryNodeLines. B1 (OpenVersion), B2 (RestoreVersion).
-- name: HistoryLine :one
SELECT h.*,
    CAST(h.object_key IS NOT NULL
         AND (EXISTS (SELECT 1 FROM history_blobs b WHERE b.object_key = h.object_key)
              OR EXISTS (SELECT 1 FROM nodes n WHERE n.object_key = h.object_key)) AS INTEGER) AS kept
FROM node_history h WHERE h.id = sqlc.arg(id) AND h.node_id = sqlc.arg(node_id);

-- HistoryFolderChanges lists the lines between from and to (both included)
-- that change the listing of a folder: an item in it (created, changed,
-- renamed, trashed, restored, gone, or whose `narrowed` changed) or moved
-- out of it. Not the baseline. Oldest first, at most `limit` lines: the
-- caller drops what the viewer may not see and groups by `at`. B1
-- (Activity). A UNION, not an OR: each half reads its own index
-- (node_history_parent, node_history_prev), not every line of the space in
-- the window; UNION drops the line found by both (a rename in the folder).
-- name: HistoryFolderChanges :many
SELECT a.id, a.node_id, a.at, a.kind, a.parent_id, a.prev_parent_id, a.narrowed FROM node_history a
WHERE a.space_id = sqlc.arg(space_id) AND a.parent_id = sqlc.arg(folder_id)
  AND a.at >= sqlc.arg(from_at) AND a.at <= sqlc.arg(to_at) AND a.kind <> 'baseline'
UNION
SELECT b.id, b.node_id, b.at, b.kind, b.parent_id, b.prev_parent_id, b.narrowed FROM node_history b
WHERE b.space_id = sqlc.arg(space_id) AND b.prev_parent_id = sqlc.arg(folder_id)
  AND b.at >= sqlc.arg(from_at) AND b.at <= sqlc.arg(to_at) AND b.kind <> 'baseline'
ORDER BY at, id LIMIT sqlc.arg(max_lines);

-- HistoryRootChanges is HistoryFolderChanges for the root of a space: a
-- line at the root, or a move out of it (a move line keeps the parent
-- before in prev_parent_id, NULL for the root). B1 (Activity). Two halves,
-- each on its index (node_history_parent, node_history_root_out); they
-- never meet (parent_id NULL or not).
-- name: HistoryRootChanges :many
SELECT a.id, a.node_id, a.at, a.kind, a.parent_id, a.prev_parent_id, a.narrowed FROM node_history a
WHERE a.space_id = sqlc.arg(space_id) AND a.parent_id IS NULL
  AND a.at >= sqlc.arg(from_at) AND a.at <= sqlc.arg(to_at) AND a.kind <> 'baseline'
UNION ALL
SELECT b.id, b.node_id, b.at, b.kind, b.parent_id, b.prev_parent_id, b.narrowed FROM node_history b
WHERE b.space_id = sqlc.arg(space_id) AND b.kind = 'move' AND b.prev_parent_id IS NULL AND b.parent_id IS NOT NULL
  AND b.at >= sqlc.arg(from_at) AND b.at <= sqlc.arg(to_at)
ORDER BY at, id LIMIT sqlc.arg(max_lines);

-- HistoryBlobsReleasedBefore lists the old contents replaced before a date,
-- all spaces, oldest first: the purge by age (before = now - retention),
-- and Erase with before = the largest date. B2.
-- name: HistoryBlobsReleasedBefore :many
SELECT * FROM history_blobs WHERE released_at < sqlc.arg(before) ORDER BY released_at, object_key LIMIT sqlc.arg(max_rows);

-- HistoryBlobsOldestInSpace lists the oldest old contents of one space:
-- the cap of a space with a quota. B2.
-- name: HistoryBlobsOldestInSpace :many
SELECT * FROM history_blobs WHERE space_id = sqlc.arg(space_id) ORDER BY released_at, object_key LIMIT sqlc.arg(max_rows);

-- HistoryUnquotedSpacesBySize lists the spaces without a quota (shared
-- spaces, accounts without one) that keep old contents, the largest first:
-- past their common cap, the purge takes from the first one
-- (HistoryBlobsOldestInSpace), then asks again. B2.
-- name: HistoryUnquotedSpacesBySize :many
SELECT b.space_id, CAST(count(*) AS INTEGER) AS versions, CAST(sum(b.size) AS INTEGER) AS bytes
FROM history_blobs b
JOIN spaces s ON s.id = b.space_id
LEFT JOIN users u ON u.id = s.owner_id
WHERE u.quota_bytes IS NULL
GROUP BY b.space_id
ORDER BY bytes DESC, b.space_id;

-- HistoryDeleteBlob forgets one old content; in the same transaction the
-- caller queues its key (InsertPendingBlobDelete) and deletes the object
-- after the commit. B2.
-- name: HistoryDeleteBlob :execrows
DELETE FROM history_blobs WHERE object_key = ?;

-- HistoryUsage returns, per space the history follows, its floor, the old
-- contents it keeps and the quota of its owner (NULL: no quota). B2
-- (Usage, the caps).
-- name: HistoryUsage :many
SELECT hs.space_id, hs.floor_at,
       CAST(count(b.object_key) AS INTEGER) AS versions,
       CAST(coalesce(sum(b.size), 0) AS INTEGER) AS bytes,
       u.quota_bytes
FROM history_spaces hs
JOIN spaces s ON s.id = hs.space_id
LEFT JOIN users u ON u.id = s.owner_id
LEFT JOIN history_blobs b ON b.space_id = hs.space_id
GROUP BY hs.space_id
ORDER BY hs.space_id;

-- HistoryCompact removes, by chunks, the lines of a space that nothing
-- after the floor needs: for each node, the lines before the floor except
-- its last one (the state at the floor), and all its lines before the
-- floor when that last one is "gone". The first line of a node that names
-- an old content still kept (history_blobs) stays too: that version stays
-- listed and restorable, with its date, though it lies under the floor (after Disable then Enable,
-- the floor jumps to the restart while the old versions age on). A rebuild
-- at the floor or after is the same before and after. Run it after HistoryAdvanceFloor, until it
-- answers less than a chunk, with from_at = compacted_at of the space (0
-- compacts everything: slow on a big space), then HistorySetCompacted. It only looks at the nodes that have a
-- line from from_at to the floor: what lay under from_at was compacted by
-- the last run, so the work follows the changes of the period, not the size
-- of the space. B2.
-- name: HistoryCompact :execrows
DELETE FROM node_history WHERE id IN (
    SELECT h.id
    FROM (SELECT DISTINCT c.node_id FROM node_history c
          WHERE c.space_id = sqlc.arg(space_id) AND c.at >= sqlc.arg(from_at) AND c.at < sqlc.arg(floor_at)) cand
    CROSS JOIN node_history h ON h.node_id = cand.node_id
    WHERE h.at < sqlc.arg(floor_at)
      AND NOT (h.object_key IS NOT NULL
               AND EXISTS (SELECT 1 FROM history_blobs k WHERE k.object_key = h.object_key)
               AND NOT EXISTS (SELECT 1 FROM node_history z
                               WHERE z.node_id = h.node_id AND z.id < h.id AND z.object_key = h.object_key))
      AND (h.id < (SELECT max(x.id) FROM node_history x WHERE x.node_id = h.node_id AND x.at < sqlc.arg(floor_at))
           OR (SELECT y.kind FROM node_history y WHERE y.node_id = h.node_id AND y.at < sqlc.arg(floor_at)
               ORDER BY y.id DESC LIMIT 1) = 'gone')
    LIMIT sqlc.arg(max_rows)
);

-- HistoryDeleteSpaceLines removes, by chunks, the lines of one space: the
-- space of a deleted account, of which nothing survives. B2.
-- name: HistoryDeleteSpaceLines :execrows
DELETE FROM node_history WHERE id IN (
    SELECT d.id FROM node_history d WHERE d.space_id = sqlc.arg(space_id) LIMIT sqlc.arg(max_rows)
);

-- HistoryDeleteSpace forgets a space, once its lines and old contents are
-- gone. B2.
-- name: HistoryDeleteSpace :exec
DELETE FROM history_spaces WHERE space_id = ?;

-- HistoryEraseLines removes, by chunks, every line (Erase). B2.
-- name: HistoryEraseLines :execrows
DELETE FROM node_history WHERE id IN (SELECT e.id FROM node_history e ORDER BY e.id LIMIT sqlc.arg(max_rows));

-- HistoryEraseSpaces forgets every space, last step of Erase. B2.
-- name: HistoryEraseSpaces :exec
DELETE FROM history_spaces;

-- HistoryCountAll counts everything Erase would delete. B2 (Counts with no
-- ids, the removal dialog). An old content still used by a node or a
-- thumbnail is left out: Erase forgets it, but the delete keeps its object
-- (the in_use of BlobKeyInUse, blobs.sql), so erasing frees none of it.
-- name: HistoryCountAll :one
WITH erased AS (
    SELECT b.size FROM history_blobs b
    WHERE NOT EXISTS (SELECT 1 FROM nodes n WHERE n.object_key = b.object_key)
      AND NOT EXISTS (SELECT 1 FROM thumbnails t WHERE t.object_key = b.object_key)
)
SELECT CAST((SELECT count(*) FROM erased) AS INTEGER) AS versions,
       CAST((SELECT coalesce(sum(size), 0) FROM erased) AS INTEGER) AS bytes,
       CAST((SELECT count(*) FROM node_history) AS INTEGER) AS lines;

-- HistoryCountNodes counts the old contents and lines of some nodes, what
-- deleting them for good erases with them (the caller passes the nodes
-- inside too, those the viewer may see). A node with old versions always
-- has lines (the purge keeps the last line of a node). B2 (Counts).
-- name: HistoryCountNodes :one
WITH n AS (
    SELECT l.node_id, count(*) AS lines FROM node_history l WHERE l.node_id IN (sqlc.slice(ids)) GROUP BY l.node_id
)
SELECT CAST((SELECT count(*) FROM history_blobs b JOIN n ON n.node_id = b.node_id) AS INTEGER) AS versions,
       CAST((SELECT coalesce(sum(b.size), 0) FROM history_blobs b JOIN n ON n.node_id = b.node_id) AS INTEGER) AS bytes,
       CAST((SELECT coalesce(sum(n.lines), 0) FROM n) AS INTEGER) AS lines;

-- HistoryDeleteSettings forgets the settings, last step of Erase. B2.
-- name: HistoryDeleteSettings :exec
DELETE FROM history_settings;

-- HistoryHasData reports whether anything of the history is left: the
-- hourly purge has nothing to do otherwise. B2.
-- name: HistoryHasData :one
SELECT CAST(EXISTS (SELECT 1 FROM history_spaces) OR EXISTS (SELECT 1 FROM history_blobs)
            OR EXISTS (SELECT 1 FROM node_history) AS INTEGER) AS has_data;

-- HistoryFollowNewSpace starts recording a managed space created while the
-- history records (some space is recording), with its floor at its
-- creation; nothing when the history is off. The code that creates the
-- space calls it in the same transaction (no trigger: a mounted space has
-- no history). B2.
-- name: HistoryFollowNewSpace :exec
INSERT INTO history_spaces (space_id, recording, floor_at)
SELECT sqlc.arg(space_id), 1, sqlc.arg(floor_at)
WHERE EXISTS (SELECT 1 FROM history_spaces h WHERE h.recording = 1)
ON CONFLICT (space_id) DO UPDATE SET recording = 1, floor_at = excluded.floor_at, compacted_at = 0;

-- HistoryOwnedSpaceIDs lists the followed spaces of an account. B2 (the
-- deletion of an account: nothing of it survives).
-- name: HistoryOwnedSpaceIDs :many
SELECT h.space_id FROM history_spaces h JOIN spaces s ON s.id = h.space_id
WHERE s.owner_id = sqlc.arg(owner_id) ORDER BY h.space_id;

-- HistoryLostSpaceIDs lists the spaces whose history outlived them: a row
-- of history_spaces whose space is gone, or lines of a space with no row.
-- The purge deletes what is left of them. B2.
-- name: HistoryLostSpaceIDs :many
SELECT h.space_id FROM history_spaces h WHERE NOT EXISTS (SELECT 1 FROM spaces s WHERE s.id = h.space_id)
UNION
SELECT DISTINCT l.space_id FROM node_history l
WHERE NOT EXISTS (SELECT 1 FROM history_spaces h2 WHERE h2.space_id = l.space_id);

-- HistorySpaceBlobKeys lists the old contents of one space (a lost space:
-- the purge forgets them). B2.
-- name: HistorySpaceBlobKeys :many
SELECT object_key FROM history_blobs WHERE space_id = sqlc.arg(space_id) ORDER BY object_key LIMIT sqlc.arg(max_rows);

-- NodesHistoryBlobKeys lists the old contents of some nodes, to delete
-- with them for good (the chunks of a big deletion). B2.
-- name: NodesHistoryBlobKeys :many
SELECT object_key FROM history_blobs WHERE node_id IN (sqlc.slice(ids));
