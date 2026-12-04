-- The task queue (migration 00028, internal/tasks). Dates are Unix
-- milliseconds.

-- name: InsertTask :one
-- Nothing when the same task is already queued or running
-- (tasks_one_active), or when the account already has max_active tasks
-- queued or running: the caller then looks for the same task with
-- FindActiveTask. One statement, so the count and the insert are atomic
-- (a write statement holds SQLite's write lock from its start): requests at
-- the same moment never pass the cap.
INSERT INTO tasks (owner_id, kind, input_node_id, params, created_at, updated_at, by_token)
SELECT CAST(@owner_id AS INTEGER), CAST(@kind AS TEXT), sqlc.narg('input_node_id'), CAST(@params AS TEXT),
    CAST(@now AS INTEGER), CAST(@now AS INTEGER), CAST(@by_token AS INTEGER)
WHERE (SELECT count(*) FROM tasks AS a WHERE a.owner_id = @owner_id AND a.state IN ('queued', 'running'))
    < CAST(@max_active AS INTEGER)
ON CONFLICT DO NOTHING
RETURNING *;

-- name: FindActiveTask :one
SELECT * FROM tasks
WHERE owner_id = @owner_id AND kind = @kind AND ifnull(input_node_id, '') = ifnull(@input_node_id, '')
    AND params = @params AND state IN ('queued', 'running')
LIMIT 1;

-- name: CountActiveTasks :one
SELECT count(*) FROM tasks WHERE owner_id = ? AND state IN ('queued', 'running');

-- name: GetTask :one
SELECT * FROM tasks WHERE id = ?;

-- name: NextTask :one
-- The next task to run among the kinds registered: the account with the
-- fewest tasks running first, then the one whose last start is the
-- oldest (never started: first), then the oldest task. One account with
-- many queued tasks takes turns with the others instead of going first.
SELECT t.* FROM tasks AS t
WHERE t.state = 'queued' AND t.kind IN (sqlc.slice('kinds'))
ORDER BY
    (SELECT count(*) FROM tasks AS r WHERE r.owner_id = t.owner_id AND r.state = 'running'),
    ifnull((SELECT max(s.started_at) FROM tasks AS s WHERE s.owner_id = t.owner_id), 0),
    t.id
LIMIT 1;

-- name: ClaimTask :execrows
UPDATE tasks
SET state = 'running', progress = 0, attempts = attempts + 1, started_at = @now, updated_at = @now
WHERE id = @id AND state = 'queued';

-- name: FinishTask :execrows
UPDATE tasks
SET state = @state, progress = @progress, output_node_id = @output_node_id, error_code = @error_code,
    finished_at = @now, updated_at = @now
WHERE id = @id AND state = 'running';

-- name: CancelQueuedTask :execrows
UPDATE tasks
SET state = 'cancelled', finished_at = @now, updated_at = @now
WHERE id = @id AND state = 'queued';

-- name: RetryTask :execrows
-- Nothing when the task did not fail, or when its account already has
-- max_active tasks queued or running (one statement, as InsertTask).
-- A retry with an API token marks the task by_token; one with a session
-- keeps the mark it had (migration 00033). The summary of the last run
-- (result) goes: a run that starts again reports its own.
UPDATE tasks
SET state = 'queued', progress = 0, output_node_id = NULL, error_code = NULL, result = NULL,
    started_at = NULL, finished_at = NULL, updated_at = @now,
    by_token = max(by_token, CAST(@by_token AS INTEGER))
WHERE tasks.id = @id AND tasks.owner_id = @owner_id AND tasks.state = 'failed'
    AND (SELECT count(*) FROM tasks AS a WHERE a.owner_id = @owner_id AND a.state IN ('queued', 'running'))
        < CAST(@max_active AS INTEGER);

-- name: ResetRunningTasks :execrows
-- At start: what a stop left running goes back to the queue.
UPDATE tasks SET state = 'queued', updated_at = @now WHERE state = 'running';

-- name: ListTasks :many
-- The tasks of one account changed since a moment (0: all), with those
-- still queued or running (their progress moves without a write): the
-- active ones first, so that the limit never leaves one out, then newest
-- first.
SELECT * FROM tasks
WHERE owner_id = @owner_id AND (updated_at >= @since OR state IN ('queued', 'running'))
ORDER BY state IN ('queued', 'running') DESC, id DESC
LIMIT @lim;

-- name: PurgeTasks :execrows
DELETE FROM tasks
WHERE state IN ('done', 'failed', 'cancelled') AND finished_at < @before;

-- name: FailQueuedTasksOfKind :execrows
-- A kind is gone (its addon was removed, stopped or put in error): its
-- waiting tasks fail rather than wait for good.
UPDATE tasks
SET state = 'failed', error_code = @error_code, finished_at = @now, updated_at = @now
WHERE kind = @kind AND state = 'queued';

-- name: SetTaskResult :exec
-- The report of a task (an import's summary), written by its run before it
-- ends, whatever the end: done, failed or cancelled.
UPDATE tasks SET result = @result WHERE id = @id;

-- name: ActiveTasksOfKind :many
-- The tasks of an account of one kind still queued or running.
SELECT id FROM tasks WHERE owner_id = @owner_id AND kind = @kind AND state IN ('queued', 'running');
