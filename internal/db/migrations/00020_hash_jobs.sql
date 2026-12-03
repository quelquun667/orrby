-- Content hashes (v0.2): the queue of the background worker that fills
-- nodes.sha256 for the files the upload did not hash (mounted spaces, files
-- from before 0.2), and the trigger that forgets a hash once the content it
-- describes has changed. Only additions.
--
-- One row per file to hash. running marks a job a worker holds; Orrby
-- clears it at start (one Orrby per database), so a job held at a crash
-- runs again. attempts counts the tries that did not end with the storage
-- down; not_before delays a job after the storage was down. The row goes
-- with its node deleted for good.

-- +goose Up
CREATE TABLE hash_jobs (
    node_id    TEXT    PRIMARY KEY REFERENCES nodes (id) ON DELETE CASCADE,
    attempts   INTEGER NOT NULL DEFAULT 0,
    not_before INTEGER NOT NULL DEFAULT 0,
    running    INTEGER NOT NULL DEFAULT 0 CHECK (running IN (0, 1))
) WITHOUT ROWID;
CREATE INDEX hash_jobs_due ON hash_jobs (running, not_before);

-- A file whose content changed (same columns as nodes_preview_change: a
-- new object, a new size, a new modification or change time on the disk)
-- loses its hash. An UPDATE that writes a new hash along with the new
-- content (the upload, at completion) keeps it: only a statement that
-- leaves sha256 as it was clears it. A node without a hash costs no write,
-- so a rescan of a mounted space, whose files have none until hashed, pays
-- only the test.
-- +goose StatementBegin
CREATE TRIGGER nodes_sha256_change AFTER UPDATE OF size, object_key, fs_mtime_ns, fs_ctime_ns ON nodes
WHEN OLD.sha256 IS NOT NULL AND NEW.sha256 IS OLD.sha256
    AND (OLD.size IS NOT NEW.size OR OLD.object_key IS NOT NEW.object_key
         OR OLD.fs_mtime_ns IS NOT NEW.fs_mtime_ns OR OLD.fs_ctime_ns IS NOT NEW.fs_ctime_ns)
BEGIN
    UPDATE nodes SET sha256 = NULL WHERE id = NEW.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER nodes_sha256_change;
DROP INDEX hash_jobs_due;
DROP TABLE hash_jobs;
