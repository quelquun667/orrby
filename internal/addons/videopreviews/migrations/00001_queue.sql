-- Video previews: where the addon is in the change feed, its queue of
-- videos to make a poster of, and what it learnt of each one (duration,
-- picture size, how many posters it stored).

-- +goose Up

-- One row: the cursor in the change feed (Host.Changes), and the position
-- of a rescan in progress (NULL when none): the id of the last file looked
-- at, '' at its start.
CREATE TABLE a_videopreviews_state (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    cursor     INTEGER NOT NULL,
    scan_after TEXT
);

-- The queue. version is the file's size and modification time when it was
-- queued; attempts counts the tries that failed for the file itself (a
-- Tools service that is down counts nothing); failed marks a file given up
-- until its content changes; not_before (Unix seconds) delays a try.
CREATE TABLE a_videopreviews_jobs (
    node_id    TEXT    PRIMARY KEY,
    version    TEXT    NOT NULL,
    attempts   INTEGER NOT NULL DEFAULT 0,
    not_before INTEGER NOT NULL DEFAULT 0,
    failed     INTEGER NOT NULL DEFAULT 0 CHECK (failed IN (0, 1)),
    last_error TEXT    NOT NULL DEFAULT ''
);

CREATE INDEX a_videopreviews_jobs_due ON a_videopreviews_jobs (failed, not_before);

-- What a probe said of a video whose posters were stored, for the version
-- they were made of. duration is in seconds, NULL when unknown.
CREATE TABLE a_videopreviews_media (
    node_id  TEXT    PRIMARY KEY,
    version  TEXT    NOT NULL,
    duration REAL,
    width    INTEGER NOT NULL DEFAULT 0,
    height   INTEGER NOT NULL DEFAULT 0,
    posters  INTEGER NOT NULL DEFAULT 0,
    made_at  INTEGER NOT NULL
);

-- +goose Down
DROP TABLE a_videopreviews_media;
DROP INDEX a_videopreviews_jobs_due;
DROP TABLE a_videopreviews_jobs;
DROP TABLE a_videopreviews_state;
