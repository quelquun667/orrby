-- Content hashes (v0.2): the triggers that fill hash_jobs (00020). A file
-- is worth hashing only while another live file of the same space has its
-- size: the Storage page groups duplicates by space, and two files of
-- different sizes are never the same. So a file is queued when it lands
-- (or is restored, or moved) next to a file of its size, or when its
-- content changes while it shares its size; the uploads of the managed
-- space arrive with their hash and are not queued themselves. Only
-- additions.
--
-- Each trigger queues at most two rows and reads at most two other nodes,
-- through nodes_space_size (00022): a scan of a mounted space with many
-- files of one size does not pay for all of them at each file. The first
-- two files of a size queue each other; the next ones queue themselves
-- (the others were queued when the second one came). Files that were
-- there before 0.2 are queued by the Storage page (QueueHashCandidates).

-- +goose Up

-- +goose StatementBegin
CREATE TRIGGER nodes_hash_insert AFTER INSERT ON nodes
WHEN NEW.is_dir = 0 AND NEW.deleted_at IS NULL AND NEW.size > 0
BEGIN
    -- The new file, when it has no hash and another file has its size.
    INSERT OR IGNORE INTO hash_jobs (node_id)
    SELECT NEW.id WHERE NEW.sha256 IS NULL AND EXISTS (
        SELECT 1 FROM nodes
        WHERE space_id = NEW.space_id AND size = NEW.size AND is_dir = 0 AND deleted_at IS NULL
            AND id <> NEW.id);
    -- The other file of that size, when there is exactly one: it shares
    -- its size only from now on.
    INSERT OR IGNORE INTO hash_jobs (node_id)
    SELECT id FROM (
        SELECT id, sha256 FROM nodes
        WHERE space_id = NEW.space_id AND size = NEW.size AND is_dir = 0 AND deleted_at IS NULL
            AND id <> NEW.id
        LIMIT 2) AS twins
    WHERE sha256 IS NULL AND (
        SELECT count(*) FROM (
            SELECT 1 FROM nodes
            WHERE space_id = NEW.space_id AND size = NEW.size AND is_dir = 0 AND deleted_at IS NULL
                AND id <> NEW.id
            LIMIT 2)) = 1;
END;
-- +goose StatementEnd

-- A file whose content changed (the columns of nodes_sha256_change, whose
-- hash that trigger clears), restored from the trash, or moved to another
-- space. A statement that writes a new hash along with the content is not
-- a change to hash again.
-- +goose StatementBegin
CREATE TRIGGER nodes_hash_change AFTER UPDATE OF size, object_key, fs_mtime_ns, fs_ctime_ns, deleted_at, space_id ON nodes
WHEN NEW.is_dir = 0 AND NEW.deleted_at IS NULL AND NEW.size > 0 AND NEW.sha256 IS OLD.sha256
    AND (OLD.size IS NOT NEW.size OR OLD.object_key IS NOT NEW.object_key
         OR OLD.fs_mtime_ns IS NOT NEW.fs_mtime_ns OR OLD.fs_ctime_ns IS NOT NEW.fs_ctime_ns
         OR OLD.deleted_at IS NOT NULL OR OLD.space_id IS NOT NEW.space_id)
BEGIN
    -- The file itself: its hash is gone with its content, or it had none.
    INSERT OR IGNORE INTO hash_jobs (node_id)
    SELECT NEW.id
    WHERE (NEW.sha256 IS NULL OR OLD.size IS NOT NEW.size OR OLD.object_key IS NOT NEW.object_key
           OR OLD.fs_mtime_ns IS NOT NEW.fs_mtime_ns OR OLD.fs_ctime_ns IS NOT NEW.fs_ctime_ns)
        AND EXISTS (
            SELECT 1 FROM nodes
            WHERE space_id = NEW.space_id AND size = NEW.size AND is_dir = 0 AND deleted_at IS NULL
                AND id <> NEW.id);
    -- The one other file of its new size, as at insert. A file that keeps
    -- its size and its place changes nothing for the others.
    INSERT OR IGNORE INTO hash_jobs (node_id)
    SELECT id FROM (
        SELECT id, sha256 FROM nodes
        WHERE space_id = NEW.space_id AND size = NEW.size AND is_dir = 0 AND deleted_at IS NULL
            AND id <> NEW.id
        LIMIT 2) AS twins
    WHERE sha256 IS NULL
        AND (OLD.size IS NOT NEW.size OR OLD.deleted_at IS NOT NULL OR OLD.space_id IS NOT NEW.space_id)
        AND (
            SELECT count(*) FROM (
                SELECT 1 FROM nodes
                WHERE space_id = NEW.space_id AND size = NEW.size AND is_dir = 0 AND deleted_at IS NULL
                    AND id <> NEW.id
                LIMIT 2)) = 1;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER nodes_hash_change;
DROP TRIGGER nodes_hash_insert;
