-- The audit log (migration 00032, internal/audit; the audit issue #277).
-- Dates are Unix seconds. Rows are never changed (trigger
-- audit_log_no_update); only the retention purge deletes them.

-- name: InsertAuditEvent :one
INSERT INTO audit_log (at, actor_id, actor_name, action, target_kind, target_id, target_label,
    space_id, space_name, ip, details)
VALUES (@at, sqlc.narg('actor_id'), @actor_name, @action, @target_kind, @target_id, @target_label,
    sqlc.narg('space_id'), @space_name, @ip, @details)
RETURNING id;

-- The pages of the Journal, newest first, before the id @before (0 for
-- the first page). Every query keeps the other filters, each off when NULL:
-- the person, the area (the part of the action before the dot, "auth" for
-- every sign-in event), the space, and the period [from, to). Each query
-- has its index ending with id, so that the page is a search, never a scan
-- of the log: internal/audit.List picks the one of the most selective
-- filter (a person, then a space, then an area), and TestListUsesAnIndex
-- checks the plans. The page bound is written as a CASE, never as
-- "id < @before OR @before = 0", which no index can serve.
--
-- ListAuditEvents: no person, space nor area (the primary key).
-- name: ListAuditEvents :many
SELECT * FROM audit_log
WHERE id < CASE WHEN CAST(@before AS INTEGER) = 0 THEN 9223372036854775807 ELSE CAST(@before AS INTEGER) END
  AND (at >= sqlc.narg('from_at') OR sqlc.narg('from_at') IS NULL)
  AND (at < sqlc.narg('to_at') OR sqlc.narg('to_at') IS NULL)
ORDER BY id DESC
LIMIT @page_size;

-- ListAuditEventsOfActor: one person (index audit_log_actor).
-- name: ListAuditEventsOfActor :many
SELECT * FROM audit_log
WHERE actor_id = CAST(@actor_id AS INTEGER)
  AND id < CASE WHEN CAST(@before AS INTEGER) = 0 THEN 9223372036854775807 ELSE CAST(@before AS INTEGER) END
  AND (area = sqlc.narg('area') OR sqlc.narg('area') IS NULL)
  AND (space_id = sqlc.narg('space_id') OR sqlc.narg('space_id') IS NULL)
  AND (at >= sqlc.narg('from_at') OR sqlc.narg('from_at') IS NULL)
  AND (at < sqlc.narg('to_at') OR sqlc.narg('to_at') IS NULL)
ORDER BY id DESC
LIMIT @page_size;

-- ListAuditEventsOfSpace: one space, no person (index audit_log_space).
-- name: ListAuditEventsOfSpace :many
SELECT * FROM audit_log
WHERE space_id = CAST(@space_id AS INTEGER)
  AND id < CASE WHEN CAST(@before AS INTEGER) = 0 THEN 9223372036854775807 ELSE CAST(@before AS INTEGER) END
  AND (area = sqlc.narg('area') OR sqlc.narg('area') IS NULL)
  AND (at >= sqlc.narg('from_at') OR sqlc.narg('from_at') IS NULL)
  AND (at < sqlc.narg('to_at') OR sqlc.narg('to_at') IS NULL)
ORDER BY id DESC
LIMIT @page_size;

-- ListAuditEventsOfArea: one area, no person nor space (index
-- audit_log_area).
-- name: ListAuditEventsOfArea :many
SELECT * FROM audit_log
WHERE area = CAST(@area AS TEXT)
  AND id < CASE WHEN CAST(@before AS INTEGER) = 0 THEN 9223372036854775807 ELSE CAST(@before AS INTEGER) END
  AND (at >= sqlc.narg('from_at') OR sqlc.narg('from_at') IS NULL)
  AND (at < sqlc.narg('to_at') OR sqlc.narg('to_at') IS NULL)
ORDER BY id DESC
LIMIT @page_size;

-- PurgeAuditLogBatch deletes at most @batch of the rows older than the
-- retention, oldest first (audit.Purge loops, one statement at a time, so
-- that the write lock is never held long).
-- name: PurgeAuditLogBatch :execrows
DELETE FROM audit_log
WHERE id IN (SELECT old.id FROM audit_log AS old WHERE old.at < @before_at ORDER BY old.at LIMIT @batch);

-- CountAuditReasonSince counts the lines of one action since @since_at
-- whose details.reason is @reason: the uploads refused by a quota or a
-- file type rule these 30 days (the Quotas page, #277). The area narrows
-- the search to its index.
-- name: CountAuditReasonSince :one
SELECT count(*) FROM audit_log
WHERE area = CAST(@area AS TEXT)
  AND action = CAST(@action AS TEXT)
  AND at >= @since_at
  AND json_extract(details, '$.reason') = CAST(@reason AS TEXT);
