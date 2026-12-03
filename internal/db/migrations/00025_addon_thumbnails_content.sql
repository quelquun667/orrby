-- The thumbnails an addon made (made_by, migration 00023) go when the
-- content of their file changes, on the very condition that writes a
-- "content" change to the feed (node_changes_content): a video poster never
-- shows a frame of an older version, and the addon that follows the feed
-- learns of every poster it lost. Orrby's own thumbnails are left to the
-- preview worker, which replaces them (nodes_preview_change). The file's
-- thumbnail state goes back to none when no thumbnail is left, until the
-- addon makes a new one; an addon that is removed makes none, so the file
-- keeps none until the addon is added again. Only additions.

-- +goose Up
-- +goose StatementBegin
CREATE TRIGGER thumbnails_addon_content AFTER UPDATE OF is_dir, object_key, size, mtime, fs_mtime_ns ON nodes
WHEN (NEW.is_dir IS NOT OLD.is_dir
      OR (NEW.is_dir = 0 AND (NEW.object_key IS NOT OLD.object_key OR NEW.size IS NOT OLD.size
                              OR NEW.mtime IS NOT OLD.mtime OR NEW.fs_mtime_ns IS NOT OLD.fs_mtime_ns)))
    AND EXISTS (SELECT 1 FROM thumbnails WHERE node_id = NEW.id AND made_by IS NOT NULL)
BEGIN
    DELETE FROM thumbnails WHERE node_id = NEW.id AND made_by IS NOT NULL;
    UPDATE nodes SET thumb_state = 'none'
    WHERE id = NEW.id AND thumb_state = 'ready'
        AND NOT EXISTS (SELECT 1 FROM thumbnails WHERE node_id = NEW.id);
END;
-- +goose StatementEnd

-- The type of a file read from its content by the preview worker (a file of
-- a mounted space is first named by its extension, and the extension is
-- often unknown: .mkv, .mov) writes a "content" change to the feed, unless
-- the same update changed the content itself (node_changes_content writes
-- it): an addon that follows the feed for a type (Video previews) learns of
-- a file that became a video. Nothing is dropped: the bytes are the same.
-- +goose StatementBegin
CREATE TRIGGER node_changes_type AFTER UPDATE OF mime ON nodes
WHEN NEW.is_dir = 0 AND NEW.deleted_at IS NULL AND NEW.mime IS NOT OLD.mime
    AND NEW.is_dir IS OLD.is_dir AND NEW.object_key IS OLD.object_key AND NEW.size IS OLD.size
    AND NEW.mtime IS OLD.mtime AND NEW.fs_mtime_ns IS OLD.fs_mtime_ns
BEGIN
    INSERT INTO node_changes (node_id, space_id, kind) VALUES (NEW.id, NEW.space_id, 'content');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER node_changes_type;
DROP TRIGGER thumbnails_addon_content;
