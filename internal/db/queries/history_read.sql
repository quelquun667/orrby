-- Version history, reading (issue #201, work B1): the queries of
-- internal/history that history.sql does not have. Kept in a file of their
-- own so the other works on history.sql do not collide with them.

-- HistoryBlobKeysIn returns those of keys that history_blobs keeps (an old
-- content still stored). With NodeKeysIn: whether the content of a line is
-- still kept, for a batch of lines at once.
-- name: HistoryBlobKeysIn :many
SELECT object_key FROM history_blobs WHERE object_key IN (sqlc.slice(keys));

-- NodeKeysIn returns those of keys a node names (a current content).
-- name: NodeKeysIn :many
SELECT DISTINCT object_key FROM nodes WHERE object_key IN (sqlc.slice(keys));

-- HistoryVersionAuthors returns the events of a node that name a content,
-- oldest first, with who wrote them (users deleted since have no name):
-- the caller takes, for each version, the last event of its object up to
-- the version's date. By space and node: node_events_node (space_id, node_id),
-- not a scan of the log (a node never changes space).
-- name: HistoryVersionAuthors :many
SELECT e.object_key, e.at, CAST(coalesce(e.user_id, 0) AS INTEGER) AS user_id,
       CAST(coalesce(u.username, '') AS TEXT) AS username
FROM node_events e LEFT JOIN users u ON u.id = e.user_id
WHERE e.space_id = sqlc.arg(space_id) AND e.node_id = sqlc.arg(node_id) AND e.object_key IS NOT NULL
ORDER BY e.id;

-- HistoryLastNarrowedIn returns, for each of ids, the narrowed flag of its
-- last line (by id): a node deleted for good is judged by its last line at
-- every date (the study, section 6).
-- name: HistoryLastNarrowedIn :many
SELECT h.node_id, h.narrowed FROM node_history h
WHERE h.id IN (SELECT max(x.id) FROM node_history x WHERE x.node_id IN (sqlc.slice(ids)) GROUP BY x.node_id);
