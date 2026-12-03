-- PurgeNodeChanges deletes at most 'chunk' rows of the change feed older
-- than 'before' (unix seconds), oldest first. The core's daily task calls it
-- until it deletes fewer than 'chunk', so one transaction stays short.
-- name: PurgeNodeChanges :execrows
DELETE FROM node_changes
WHERE seq IN (
    SELECT c.seq FROM node_changes c
    WHERE c.at < sqlc.arg(before)
    ORDER BY c.seq
    LIMIT sqlc.arg(chunk)
);

-- NodeChangesAfter returns at most 'lim' changes after the cursor, oldest
-- first (Host.Changes).
-- name: NodeChangesAfter :many
SELECT seq, node_id, space_id, kind, at FROM node_changes
WHERE seq > sqlc.arg(after)
ORDER BY seq
LIMIT sqlc.arg(lim);


-- ListLiveFilesAfter is a page of the live files (not folders, not in the
-- trash, with content) whose type starts with a prefix, by id: the rescan
-- of an addon that follows the feed (Host.Nodes().Files).
-- name: ListLiveFilesAfter :many
SELECT * FROM nodes
WHERE is_dir = 0 AND deleted_at IS NULL AND (object_key IS NOT NULL OR rel_path IS NOT NULL)
    AND substr(mime, 1, length(CAST(sqlc.arg(prefix) AS TEXT))) = CAST(sqlc.arg(prefix) AS TEXT)
    AND nodes.id > sqlc.arg(after)
    -- Not the files of a deleted team space (#272).
    AND NOT EXISTS (SELECT 1 FROM spaces sp WHERE sp.id = nodes.space_id AND sp.deleted_at IS NOT NULL)
ORDER BY nodes.id LIMIT sqlc.arg(lim);

-- AddContentChange writes a "content" change to the feed for a file whose
-- thumbnails changed without its content (Orrby's own went, and an addon
-- that follows the feed can make its own).
-- name: AddContentChange :exec
INSERT INTO node_changes (node_id, space_id, kind) VALUES (?, ?, 'content');
