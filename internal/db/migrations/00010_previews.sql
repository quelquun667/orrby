-- Previews (phase 4): the thumbnail state of each file, the queue of the
-- preview worker (internal/api/previews.go), and the bookkeeping that keeps
-- thumbnails in step with their files. Only additions.

-- +goose Up

-- thumb_state is what the JSON of a node says of its thumbnail: none (not
-- an image), pending (queued, or waiting for the storage), ready, failed.
ALTER TABLE nodes ADD COLUMN thumb_state TEXT NOT NULL DEFAULT 'none'
    CHECK (thumb_state IN ('none', 'pending', 'ready', 'failed'));

-- The type of each stored thumbnail: image/jpeg, or image/png when the
-- original has transparency.
ALTER TABLE thumbnails ADD COLUMN content_type TEXT NOT NULL DEFAULT 'image/jpeg';

-- preview_jobs is the worker's queue: one row per file whose type must be
-- read from its content (mounted spaces) or whose thumbnails must be made.
-- The id is the job's version: a file that changes gets a new row (the
-- triggers below), so a worker that made thumbnails for the old content
-- finds its row gone and throws them away. AUTOINCREMENT: an id is never
-- given out twice, even after the highest row was deleted, or a new job
-- could take the id a worker is holding and pass for it.
-- running marks a job a worker holds; Orrby clears it at start (one Orrby
-- per database), so a job held at a crash runs again. attempts counts the
-- tries that did not end with the storage down; not_before delays a job
-- after the storage was down.
CREATE TABLE preview_jobs (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    node_id    TEXT    NOT NULL UNIQUE REFERENCES nodes (id) ON DELETE CASCADE,
    attempts   INTEGER NOT NULL DEFAULT 0,
    not_before INTEGER NOT NULL DEFAULT 0,
    running    INTEGER NOT NULL DEFAULT 0 CHECK (running IN (0, 1))
);

CREATE INDEX preview_jobs_due ON preview_jobs (running, not_before);

-- A new file is queued when it is in a mounted space (its type comes from
-- the extension until the worker reads it) or is an image the worker reads
-- (managed spaces: the type was read from the content at the end of the
-- upload).
-- +goose StatementBegin
CREATE TRIGGER nodes_preview_insert AFTER INSERT ON nodes
WHEN NEW.is_dir = 0 AND NEW.deleted_at IS NULL
    AND (NEW.rel_path IS NOT NULL OR NEW.mime IN ('image/png', 'image/jpeg', 'image/gif', 'image/webp'))
BEGIN
    DELETE FROM preview_jobs WHERE node_id = NEW.id;
    INSERT INTO preview_jobs (node_id) VALUES (NEW.id);
    UPDATE nodes SET thumb_state = 'pending'
    WHERE id = NEW.id AND NEW.mime IN ('image/png', 'image/jpeg', 'image/gif', 'image/webp');
END;
-- +goose StatementEnd

-- A file whose content changed (another blob, or another size, mtime or
-- ctime on the disk) is queued again, with a new job id.
-- +goose StatementBegin
CREATE TRIGGER nodes_preview_change AFTER UPDATE OF size, object_key, fs_mtime_ns, fs_ctime_ns ON nodes
WHEN NEW.is_dir = 0
    AND (OLD.size IS NOT NEW.size OR OLD.object_key IS NOT NEW.object_key
         OR OLD.fs_mtime_ns IS NOT NEW.fs_mtime_ns OR OLD.fs_ctime_ns IS NOT NEW.fs_ctime_ns)
    AND (NEW.rel_path IS NOT NULL OR NEW.mime IN ('image/png', 'image/jpeg', 'image/gif', 'image/webp'))
BEGIN
    DELETE FROM preview_jobs WHERE node_id = NEW.id;
    INSERT INTO preview_jobs (node_id) VALUES (NEW.id);
    UPDATE nodes SET thumb_state = 'pending'
    WHERE id = NEW.id AND NEW.mime IN ('image/png', 'image/jpeg', 'image/gif', 'image/webp');
END;
-- +goose StatementEnd

-- A thumbnail row that goes (its file deleted for good, by cascade, or
-- replaced by newer thumbnails) queues its object for delete, in the same
-- transaction (internal/api/blobs.go).
-- +goose StatementBegin
CREATE TRIGGER thumbnails_delete_object AFTER DELETE ON thumbnails
BEGIN
    INSERT OR IGNORE INTO pending_blob_deletes (object_key, since) VALUES (OLD.object_key, unixepoch());
END;
-- +goose StatementEnd

-- The files already there whose content may say more than their type:
-- images (their thumbnails, and a type read from the content), and files
-- of unknown type. A PDF or a text file keeps its type, and is not read
-- (on S3, one GET a file for nothing).
INSERT INTO preview_jobs (node_id)
SELECT id FROM nodes WHERE is_dir = 0 AND deleted_at IS NULL
    AND (mime LIKE 'image/%' OR mime IN ('application/octet-stream', ''))
ORDER BY created_at, id;
UPDATE nodes SET thumb_state = 'pending'
WHERE is_dir = 0 AND deleted_at IS NULL AND mime IN ('image/png', 'image/jpeg', 'image/gif', 'image/webp');

-- +goose Down
DROP TRIGGER thumbnails_delete_object;
DROP TRIGGER nodes_preview_change;
DROP TRIGGER nodes_preview_insert;
DROP INDEX preview_jobs_due;
DROP TABLE preview_jobs;
ALTER TABLE thumbnails DROP COLUMN content_type;
ALTER TABLE nodes DROP COLUMN thumb_state;
