-- Mounted spaces (phase 3bis, PLAN §3.1): the nodes of a mounted space are an
-- index of a folder on the disk, which stays the truth. A node keeps its id
-- across renames and moves made outside Orrby when the scanner finds its
-- file identity (fs_dev, fs_ino) at a new path, so its access entries, links
-- and history follow it. Device and inode numbers are stored as signed
-- 64-bit integers (the bits of the unsigned values).

-- +goose Up
ALTER TABLE nodes ADD COLUMN fs_dev INTEGER;
ALTER TABLE nodes ADD COLUMN fs_ino INTEGER;
-- Nanoseconds; the scanner compares both to tell a change (see space.Same).
ALTER TABLE nodes ADD COLUMN fs_mtime_ns INTEGER;
ALTER TABLE nodes ADD COLUMN fs_ctime_ns INTEGER;
-- Where a trashed item of a mounted space sits now: .trash/<batch>/<name>[/...].
-- rel_path keeps where it was.
ALTER TABLE nodes ADD COLUMN trash_rel_path TEXT;

CREATE UNIQUE INDEX nodes_rel_path ON nodes (space_id, rel_path)
    WHERE rel_path IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX nodes_fs_id ON nodes (space_id, fs_dev, fs_ino)
    WHERE fs_ino IS NOT NULL AND deleted_at IS NULL;

-- One row per mounted space: where its scan stands (space.State, space.Progress).
CREATE TABLE mounts (
    space_id         INTEGER PRIMARY KEY REFERENCES spaces (id) ON DELETE CASCADE,
    state            TEXT    NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'scanning', 'ready', 'offline', 'suspect_empty', 'error')),
    show_hidden      BOOLEAN NOT NULL DEFAULT 0 CHECK (show_hidden IN (0, 1)),
    -- Identity of the root at the last scan, to tell an unmounted disk (space.Offline).
    root_dev         INTEGER,
    root_ino         INTEGER,
    scan_started_at  INTEGER,
    scan_finished_at INTEGER,
    files            INTEGER NOT NULL DEFAULT 0 CHECK (files >= 0),
    dirs             INTEGER NOT NULL DEFAULT 0 CHECK (dirs >= 0),
    bytes            INTEGER NOT NULL DEFAULT 0 CHECK (bytes >= 0),
    -- JSON object: space.SkipReason -> count.
    skipped          TEXT    NOT NULL DEFAULT '{}',
    error            TEXT    NOT NULL DEFAULT ''
);

-- Mounted spaces created by the setup wizard before this migration.
INSERT INTO mounts (space_id) SELECT id FROM spaces WHERE type = 'mounted';

-- +goose Down
DROP TABLE mounts;
DROP INDEX nodes_fs_id;
DROP INDEX nodes_rel_path;
ALTER TABLE nodes DROP COLUMN trash_rel_path;
ALTER TABLE nodes DROP COLUMN fs_ctime_ns;
ALTER TABLE nodes DROP COLUMN fs_mtime_ns;
ALTER TABLE nodes DROP COLUMN fs_ino;
ALTER TABLE nodes DROP COLUMN fs_dev;
