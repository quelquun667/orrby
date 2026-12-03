-- A task asked for with an API token (v0.6, #276). Only an addition.
--
-- by_token is 1 when the request that queued the task, or the one that
-- retried it, was made with an API token of its owner. A token is never an
-- administrator (owner's decision, 2026-11-25), and a task runs maybe days
-- later, without the request: the worker reads this flag and its run
-- checks the rights again as the token would, never with the source
-- `admin` of the effective access (internal/tasks, api.RequestPerson).
-- A retry with a session keeps the flag: the task stays the token's.
-- Tasks of 0.5.0 and earlier read 0, as they were asked with a session.

-- +goose Up
ALTER TABLE tasks ADD COLUMN by_token INTEGER NOT NULL DEFAULT 0 CHECK (by_token IN (0, 1));

-- +goose Down
ALTER TABLE tasks DROP COLUMN by_token;
