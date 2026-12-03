-- The task queue (v0.4, issue #228): long work a person asked for
-- (conversions, #229), run by the core's worker (internal/tasks), at most
-- ORRBY_HEAVY_JOBS at once. Only an addition.
--
-- state:
--   queued     waiting for a slot (also a task left running by a stop: the
--              worker puts it back at start);
--   running    a worker runs it now;
--   done       finished, output_node_id names the result (if any);
--   failed     error_code says why in a word the web app translates;
--   cancelled  cancelled by its owner or an administrator.
-- A finished task (done, failed, cancelled) is kept 7 days after
-- finished_at, then removed by the core's hourly purge.
--
-- kind names the registered sort of task ("<addon id>.<name>"); a task of
-- a kind nobody registers (its addon removed) stays queued until it is
-- cancelled. params is the kind's JSON options, opaque to the core.
-- input_node_id and output_node_id carry no foreign key: the file may be
-- deleted for good while the task stays listed (the API then shows no
-- link). attempts counts the starts: a start with attempts > 0 cleans what
-- the previous one left first.
--
-- Dates are Unix milliseconds: updated_at is the cursor of the panel's
-- polling (GET /tasks?since=), which a second would make too coarse.
--
-- tasks_one_active makes the same task (owner, kind, input, params) exist
-- once while it is queued or running: asking twice returns the first.

-- +goose Up
CREATE TABLE tasks (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_id       INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind           TEXT    NOT NULL CHECK (kind <> '' AND length(kind) <= 64),
    state          TEXT    NOT NULL DEFAULT 'queued'
        CHECK (state IN ('queued', 'running', 'done', 'failed', 'cancelled')),
    progress       REAL    NOT NULL DEFAULT 0 CHECK (progress >= 0 AND progress <= 1),
    input_node_id  TEXT,
    params         TEXT    NOT NULL DEFAULT '{}' CHECK (length(params) <= 4096),
    output_node_id TEXT,
    error_code     TEXT,
    attempts       INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    created_at     INTEGER NOT NULL,
    started_at     INTEGER,
    finished_at    INTEGER,
    updated_at     INTEGER NOT NULL
);

-- The panel's list and its polling (one account, by update).
CREATE INDEX tasks_owner_updated ON tasks (owner_id, updated_at);
-- The worker's pick (queued, oldest first) and the purge (finished).
CREATE INDEX tasks_state ON tasks (state, id);
-- Fairness: the last start of each account.
CREATE INDEX tasks_owner_started ON tasks (owner_id, started_at);
CREATE UNIQUE INDEX tasks_one_active
    ON tasks (owner_id, kind, ifnull(input_node_id, ''), params)
    WHERE state IN ('queued', 'running');

-- +goose Down
DROP TABLE tasks;
