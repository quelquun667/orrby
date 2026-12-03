-- The overview of the server (Administration > Overview, issue #278). Two
-- figures that no other query gives; the people's and the spaces' use come
-- from ListUsedBytes and ListTeamSpaceUsedBytes.

-- OverviewSplit is where the room of Orrby's own files goes (managed
-- spaces; a mounted space lies on someone else's disk): the live files of
-- the personal spaces (with the objects the addons keep for people), the
-- live files of the team spaces, the trash (trashed files, and every file
-- of a deleted team space, which stays until it is purged) and the old
-- versions the history keeps.
-- name: OverviewSplit :one
SELECT
    CAST(coalesce((SELECT sum(n.size) FROM nodes n JOIN spaces s ON s.id = n.space_id
                   WHERE s.type = 'managed' AND s.owner_id IS NOT NULL AND n.deleted_at IS NULL), 0)
       + coalesce((SELECT sum(b.size) FROM addon_blobs b), 0) AS INTEGER) AS personal_bytes,
    CAST(coalesce((SELECT sum(n.size) FROM nodes n JOIN spaces s ON s.id = n.space_id
                   WHERE s.type = 'managed' AND s.owner_id IS NULL AND s.deleted_at IS NULL
                     AND n.deleted_at IS NULL), 0) AS INTEGER) AS team_bytes,
    CAST(coalesce((SELECT sum(n.size) FROM nodes n JOIN spaces s ON s.id = n.space_id
                   WHERE s.type = 'managed' AND (n.deleted_at IS NOT NULL OR s.deleted_at IS NOT NULL)), 0) AS INTEGER) AS trash_bytes,
    CAST(coalesce((SELECT sum(h.size) FROM history_blobs h), 0) AS INTEGER) AS versions_bytes;

-- OverviewGrowth is the size of the files created since a date (Unix
-- seconds) in the managed spaces, and the date of the oldest file (0 when
-- there is none): the overview shows a growth only once the server holds
-- files older than the period.
-- name: OverviewGrowth :one
SELECT
    CAST(coalesce(sum(CASE WHEN n.created_at >= sqlc.arg(since) THEN n.size ELSE 0 END), 0) AS INTEGER) AS added_bytes,
    CAST(coalesce(min(n.created_at), 0) AS INTEGER) AS oldest_at
FROM nodes n JOIN spaces s ON s.id = n.space_id
WHERE s.type = 'managed' AND n.is_dir = 0;
