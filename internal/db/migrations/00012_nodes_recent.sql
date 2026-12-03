-- Home page (phase 5): the recent files of a space, newest first, read
-- without sorting the whole space. A file's recent time is its modification
-- time on the disk in a mounted space (mtime: the scanner stamps updated_at
-- with the time of the scan), its last change in Orrby otherwise. Only an
-- addition.
-- +goose Up
CREATE INDEX nodes_recent ON nodes (space_id, coalesce(mtime, updated_at) DESC, id DESC)
    WHERE is_dir = 0 AND deleted_at IS NULL;
-- +goose Down
DROP INDEX nodes_recent;
