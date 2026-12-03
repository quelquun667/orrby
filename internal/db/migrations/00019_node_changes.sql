-- Change feed (v0.2): one row per change of a node, in order, read by
-- cursor (seq) through the addons' Host. Triggers on nodes write it, so it
-- covers managed and mounted spaces alike: the mounted-space scanner writes
-- nodes but not node_events. A core task purges the rows older than 7 days
-- (index on at). No foreign key: the row of a deleted node, of a removed
-- space, must stay readable.
--
-- kind:
--   create   a node was added (upload, new folder, found by the scanner);
--   content  a file's content changed (new object, size or modification
--            time), or a node turned from file to folder or back; a
--            folder's own dates are not a change;
--   move     its name or its parent changed (rename or move);
--   trash    it went to the trash; restore: it came back from it;
--   delete   it was deleted for good, also by a cascade (parent folder,
--            mounted space, personal space of a deleted account).
-- One UPDATE that restores and moves a node writes one row of each kind.
-- Only an addition.

-- +goose Up
CREATE TABLE node_changes (
    seq      INTEGER PRIMARY KEY AUTOINCREMENT,
    node_id  TEXT    NOT NULL,
    space_id INTEGER NOT NULL,
    kind     TEXT    NOT NULL CHECK (kind IN ('create', 'content', 'move', 'trash', 'restore', 'delete')),
    at       INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE INDEX node_changes_at ON node_changes (at);

-- +goose StatementBegin
CREATE TRIGGER node_changes_create AFTER INSERT ON nodes
BEGIN
    INSERT INTO node_changes (node_id, space_id, kind) VALUES (NEW.id, NEW.space_id, 'create');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_changes_content AFTER UPDATE OF is_dir, object_key, size, mtime, fs_mtime_ns ON nodes
WHEN NEW.is_dir IS NOT OLD.is_dir
  OR (NEW.is_dir = 0 AND (NEW.object_key IS NOT OLD.object_key OR NEW.size IS NOT OLD.size
                          OR NEW.mtime IS NOT OLD.mtime OR NEW.fs_mtime_ns IS NOT OLD.fs_mtime_ns))
BEGIN
    INSERT INTO node_changes (node_id, space_id, kind) VALUES (NEW.id, NEW.space_id, 'content');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_changes_move AFTER UPDATE OF name, parent_id ON nodes
WHEN NEW.name IS NOT OLD.name OR NEW.parent_id IS NOT OLD.parent_id
BEGIN
    INSERT INTO node_changes (node_id, space_id, kind) VALUES (NEW.id, NEW.space_id, 'move');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_changes_trash AFTER UPDATE OF deleted_at ON nodes
WHEN OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL
BEGIN
    INSERT INTO node_changes (node_id, space_id, kind) VALUES (NEW.id, NEW.space_id, 'trash');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_changes_restore AFTER UPDATE OF deleted_at ON nodes
WHEN OLD.deleted_at IS NOT NULL AND NEW.deleted_at IS NULL
BEGIN
    INSERT INTO node_changes (node_id, space_id, kind) VALUES (NEW.id, NEW.space_id, 'restore');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_changes_delete AFTER DELETE ON nodes
BEGIN
    INSERT INTO node_changes (node_id, space_id, kind) VALUES (OLD.id, OLD.space_id, 'delete');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER node_changes_delete;
DROP TRIGGER node_changes_restore;
DROP TRIGGER node_changes_trash;
DROP TRIGGER node_changes_move;
DROP TRIGGER node_changes_content;
DROP TRIGGER node_changes_create;
DROP TABLE node_changes;
