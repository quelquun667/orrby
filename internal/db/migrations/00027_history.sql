-- Version history (v0.3, issue #201). 00026 is kept for the second factor
-- (#206). Only an addition.
--
-- history_spaces names the managed spaces the history follows; triggers on
-- nodes write one node_history line per change of a node of such a space
-- while recording = 1. A mounted space never gets a row (Orrby shows its
-- folders as they are on the disk), and the triggers refuse a mounted space
-- too. They do not require the space row: when a space is deleted, its
-- nodes go by cascade after it, and each still gets its "gone" line. Nothing is written before the history addon is added: Enable (core,
-- internal/history) writes a "baseline" line per node and sets the floor.
--
-- A line is the whole state of a node after the change, valid from `at`
-- until the next line of the same node (order: id). Rebuilding a folder at
-- T takes, for each node, its last line with at <= T. There is no foreign
-- key: the lines of a node deleted for good stay (its last line is "gone").
--
-- kind:
--   baseline  the state when the history started (written by Enable);
--   create    a node was added (upload, new folder, restore of a folder
--             deleted for good);
--   content   a file's content changed (object, size), or a node turned
--             from file to folder or back;
--   move      its name or parent changed (prev_parent_id is the parent
--             before), or only `narrowed` changed (same name and place);
--   trash     it went to the trash (every node of a batch, not only the
--             top one); restore: it came back from it;
--   gone      it was deleted for good, also by a cascade (parent folder,
--             space of a deleted account): the state before, object_key
--             NULL.
-- One UPDATE that changes several things writes one line of each kind,
-- each with the whole new state.
--
-- Dates are unixepoch() (seconds), like node_changes: tests that need a
-- chosen date write `at` themselves. sha256 is the digest of the line's
-- content, NULL until the hasher computes it (node_history_meta copies it
-- into every line of the node that names the same object).
--
-- history_blobs lists the objects kept only for the history: a node named
-- the object, then stopped naming it (content replaced) while the history
-- was recording. An object named there is an old version and no other path
-- may delete it. object_key is the key of the table: it has one owner, the
-- first node that released it (INSERT OR IGNORE), so no node may ever be
-- given the object key of another node (copy by reference, dedup): the old
-- version of the second would belong to the first, and be erased with it.
-- No path does it today; CONTRIBUTING.md states the rule. A node deleted for good takes its old versions with it
-- (owner's decision, 2026-11-19: "Delete forever", "Empty trash" and the
-- 30-day purge of the trash erase the old versions too):
-- history_blobs_node_gone queues them in pending_blob_deletes in the same
-- transaction, whatever path or cascade deleted the node, recording or not.

-- +goose Up
-- The settings Enable keeps for the core (one row, written at each Enable):
-- the purge is a core task that keeps running with the addon removed, so it
-- cannot read them from the addon. retention_seconds: 1 to 365 days;
-- unquoted_max_bytes: the cap of the spaces without a quota together,
-- 0 for the default (resolved by the core).
CREATE TABLE history_settings (
    id                 INTEGER PRIMARY KEY CHECK (id = 1),
    retention_seconds  INTEGER NOT NULL CHECK (retention_seconds BETWEEN 86400 AND 31536000),
    unquoted_max_bytes INTEGER NOT NULL CHECK (unquoted_max_bytes >= 0)
);

CREATE TABLE history_spaces (
    space_id  INTEGER PRIMARY KEY,           -- no foreign key: the core removes it with the space
    recording BOOLEAN NOT NULL CHECK (recording IN (0, 1)),
    floor_at  INTEGER NOT NULL,               -- nothing before can be rebuilt
    -- the purge compacted the lines before it; 0: from the beginning (a
    -- space started again, or a purge that never finished)
    compacted_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE node_history (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    node_id        TEXT    NOT NULL,
    space_id       INTEGER NOT NULL,
    at             INTEGER NOT NULL DEFAULT (unixepoch()),
    kind           TEXT    NOT NULL CHECK (kind IN ('baseline', 'create', 'content', 'move', 'trash', 'restore', 'gone')),
    parent_id      TEXT,
    prev_parent_id TEXT,                      -- move: the parent before
    name           TEXT    NOT NULL,
    is_dir         BOOLEAN NOT NULL,
    size           INTEGER NOT NULL,
    mime           TEXT    NOT NULL,
    object_key     TEXT,
    sha256         TEXT,
    created_at     INTEGER NOT NULL,          -- nodes.created_at
    modified_at    INTEGER NOT NULL,          -- nodes.updated_at (Modified of the API)
    trashed        BOOLEAN NOT NULL,          -- deleted_at IS NOT NULL
    narrowed       BOOLEAN NOT NULL           -- inherit_acl = 0 OR hidden_without_access = 1
);
CREATE INDEX node_history_node ON node_history (node_id, id);
CREATE INDEX node_history_parent ON node_history (space_id, parent_id, at);
CREATE INDEX node_history_prev ON node_history (space_id, prev_parent_id, at) WHERE prev_parent_id IS NOT NULL;
CREATE INDEX node_history_at ON node_history (space_id, at);
-- The moves out of a space root (HistoryRootChanges): prev_parent_id NULL
-- is the root there.
CREATE INDEX node_history_root_out ON node_history (space_id, at) WHERE kind = 'move' AND prev_parent_id IS NULL;
CREATE INDEX node_history_key ON node_history (object_key) WHERE object_key IS NOT NULL;

CREATE TABLE history_blobs (
    object_key  TEXT    PRIMARY KEY,
    node_id     TEXT    NOT NULL,
    space_id    INTEGER NOT NULL,
    size        INTEGER NOT NULL,
    released_at INTEGER NOT NULL              -- when the node stopped naming it
) WITHOUT ROWID;
CREATE INDEX history_blobs_released ON history_blobs (space_id, released_at);
CREATE INDEX history_blobs_age ON history_blobs (released_at);
CREATE INDEX history_blobs_node ON history_blobs (node_id);

-- The trigger bodies use iif(), not CASE: TestMigrationsOnlyAdd reads a
-- trigger body up to its first END.

-- +goose StatementBegin
CREATE TRIGGER node_history_create AFTER INSERT ON nodes
WHEN EXISTS (SELECT 1 FROM history_spaces h WHERE h.space_id = NEW.space_id AND h.recording = 1)
 AND NOT EXISTS (SELECT 1 FROM spaces s WHERE s.id = NEW.space_id AND s.type = 'mounted')
BEGIN
    INSERT INTO node_history (node_id, space_id, kind, parent_id, name, is_dir, size, mime, object_key, sha256,
                              created_at, modified_at, trashed, narrowed)
    VALUES (NEW.id, NEW.space_id, 'create', NEW.parent_id, NEW.name, NEW.is_dir, NEW.size, NEW.mime, NEW.object_key,
            NEW.sha256, NEW.created_at, NEW.updated_at, NEW.deleted_at IS NOT NULL,
            NEW.inherit_acl = 0 OR NEW.hidden_without_access = 1);
END;
-- +goose StatementEnd

-- A new content: the old object becomes an old version (history_blobs), the
-- new one is the node's again if it was one (a version restored). A digest
-- left as it was while the object changed is stale (nodes_sha256_change
-- clears it in the same statement): the line gets NULL.
-- +goose StatementBegin
CREATE TRIGGER node_history_content AFTER UPDATE OF is_dir, object_key, size ON nodes
WHEN (NEW.is_dir IS NOT OLD.is_dir OR NEW.object_key IS NOT OLD.object_key OR NEW.size IS NOT OLD.size)
 AND EXISTS (SELECT 1 FROM history_spaces h WHERE h.space_id = NEW.space_id AND h.recording = 1)
 AND NOT EXISTS (SELECT 1 FROM spaces s WHERE s.id = NEW.space_id AND s.type = 'mounted')
BEGIN
    DELETE FROM history_blobs WHERE object_key = NEW.object_key;
    INSERT OR IGNORE INTO history_blobs (object_key, node_id, space_id, size, released_at)
    SELECT OLD.object_key, OLD.id, OLD.space_id, OLD.size, unixepoch()
    WHERE OLD.object_key IS NOT NULL AND OLD.object_key IS NOT NEW.object_key;
    INSERT INTO node_history (node_id, space_id, kind, parent_id, name, is_dir, size, mime, object_key, sha256,
                              created_at, modified_at, trashed, narrowed)
    VALUES (NEW.id, NEW.space_id, 'content', NEW.parent_id, NEW.name, NEW.is_dir, NEW.size, NEW.mime, NEW.object_key,
            iif(NEW.sha256 IS OLD.sha256, NULL, NEW.sha256), NEW.created_at, NEW.updated_at,
            NEW.deleted_at IS NOT NULL, NEW.inherit_acl = 0 OR NEW.hidden_without_access = 1);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_history_move AFTER UPDATE OF name, parent_id ON nodes
WHEN (NEW.name IS NOT OLD.name OR NEW.parent_id IS NOT OLD.parent_id)
 AND EXISTS (SELECT 1 FROM history_spaces h WHERE h.space_id = NEW.space_id AND h.recording = 1)
 AND NOT EXISTS (SELECT 1 FROM spaces s WHERE s.id = NEW.space_id AND s.type = 'mounted')
BEGIN
    INSERT INTO node_history (node_id, space_id, kind, parent_id, prev_parent_id, name, is_dir, size, mime, object_key,
                              sha256, created_at, modified_at, trashed, narrowed)
    VALUES (NEW.id, NEW.space_id, 'move', NEW.parent_id, OLD.parent_id, NEW.name, NEW.is_dir, NEW.size, NEW.mime,
            NEW.object_key, iif(NEW.object_key IS NOT OLD.object_key AND NEW.sha256 IS OLD.sha256, NULL, NEW.sha256),
            NEW.created_at, NEW.updated_at, NEW.deleted_at IS NOT NULL,
            NEW.inherit_acl = 0 OR NEW.hidden_without_access = 1);
END;
-- +goose StatementEnd

-- Only `narrowed` (who may see a node deleted for good later): a "move"
-- line in the same place.
-- +goose StatementBegin
CREATE TRIGGER node_history_narrowed AFTER UPDATE OF inherit_acl, hidden_without_access ON nodes
WHEN (NEW.inherit_acl = 0 OR NEW.hidden_without_access = 1) IS NOT (OLD.inherit_acl = 0 OR OLD.hidden_without_access = 1)
 AND EXISTS (SELECT 1 FROM history_spaces h WHERE h.space_id = NEW.space_id AND h.recording = 1)
 AND NOT EXISTS (SELECT 1 FROM spaces s WHERE s.id = NEW.space_id AND s.type = 'mounted')
BEGIN
    INSERT INTO node_history (node_id, space_id, kind, parent_id, prev_parent_id, name, is_dir, size, mime, object_key,
                              sha256, created_at, modified_at, trashed, narrowed)
    VALUES (NEW.id, NEW.space_id, 'move', NEW.parent_id, OLD.parent_id, NEW.name, NEW.is_dir, NEW.size, NEW.mime,
            NEW.object_key, iif(NEW.object_key IS NOT OLD.object_key AND NEW.sha256 IS OLD.sha256, NULL, NEW.sha256),
            NEW.created_at, NEW.updated_at, NEW.deleted_at IS NOT NULL,
            NEW.inherit_acl = 0 OR NEW.hidden_without_access = 1);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_history_trash AFTER UPDATE OF deleted_at ON nodes
WHEN (NEW.deleted_at IS NULL) IS NOT (OLD.deleted_at IS NULL)
 AND EXISTS (SELECT 1 FROM history_spaces h WHERE h.space_id = NEW.space_id AND h.recording = 1)
 AND NOT EXISTS (SELECT 1 FROM spaces s WHERE s.id = NEW.space_id AND s.type = 'mounted')
BEGIN
    INSERT INTO node_history (node_id, space_id, kind, parent_id, name, is_dir, size, mime, object_key, sha256,
                              created_at, modified_at, trashed, narrowed)
    VALUES (NEW.id, NEW.space_id, iif(NEW.deleted_at IS NULL, 'restore', 'trash'), NEW.parent_id, NEW.name,
            NEW.is_dir, NEW.size, NEW.mime, NEW.object_key,
            iif(NEW.object_key IS NOT OLD.object_key AND NEW.sha256 IS OLD.sha256, NULL, NEW.sha256),
            NEW.created_at, NEW.updated_at, NEW.deleted_at IS NOT NULL,
            NEW.inherit_acl = 0 OR NEW.hidden_without_access = 1);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER node_history_gone AFTER DELETE ON nodes
WHEN EXISTS (SELECT 1 FROM history_spaces h WHERE h.space_id = OLD.space_id AND h.recording = 1)
 AND NOT EXISTS (SELECT 1 FROM spaces s WHERE s.id = OLD.space_id AND s.type = 'mounted')
BEGIN
    INSERT INTO node_history (node_id, space_id, kind, parent_id, name, is_dir, size, mime, object_key, sha256,
                              created_at, modified_at, trashed, narrowed)
    VALUES (OLD.id, OLD.space_id, 'gone', OLD.parent_id, OLD.name, OLD.is_dir, OLD.size, OLD.mime, NULL, NULL,
            OLD.created_at, OLD.updated_at, OLD.deleted_at IS NOT NULL,
            OLD.inherit_acl = 0 OR OLD.hidden_without_access = 1);
END;
-- +goose StatementEnd

-- A node deleted for good takes its old versions with it, recording or not
-- (see the top): the cleanup deletes the queued objects after the commit,
-- and keeps any that a node or a thumbnail still names.
-- +goose StatementBegin
CREATE TRIGGER history_blobs_node_gone AFTER DELETE ON nodes
WHEN EXISTS (SELECT 1 FROM history_blobs b WHERE b.node_id = OLD.id)
BEGIN
    INSERT OR IGNORE INTO pending_blob_deletes (object_key, since)
    SELECT b.object_key, unixepoch() FROM history_blobs b WHERE b.node_id = OLD.id;
    DELETE FROM history_blobs WHERE node_id = OLD.id;
END;
-- +goose StatementEnd

-- The digest computed later, or the type read from the content, belongs to
-- every line of the node that names the same object: recording or not, the
-- lines stay true.
-- +goose StatementBegin
CREATE TRIGGER node_history_meta AFTER UPDATE OF sha256, mime ON nodes
WHEN NEW.object_key IS NOT NULL AND NEW.object_key IS OLD.object_key
 AND ((NEW.sha256 IS NOT NULL AND NEW.sha256 IS NOT OLD.sha256) OR NEW.mime IS NOT OLD.mime)
BEGIN
    UPDATE node_history SET sha256 = coalesce(NEW.sha256, sha256), mime = NEW.mime
    WHERE node_id = NEW.id AND object_key = NEW.object_key;
END;
-- +goose StatementEnd

-- A space recording again after Disable: a node deleted for good while the
-- recording was off has no "gone" line, and its last line would show it
-- alive in every rebuild after the restart. The new floor dates a "gone"
-- line for each node that has lines in the space and is no longer in nodes
-- (its older lines stay, its versions stay listable). Same transaction as
-- the restart, whoever starts it. Not on INSERT: a space never followed has
-- no line.
-- +goose StatementBegin
CREATE TRIGGER history_spaces_restart AFTER UPDATE OF recording ON history_spaces
WHEN OLD.recording = 0 AND NEW.recording = 1
BEGIN
    INSERT INTO node_history (node_id, space_id, at, kind, parent_id, name, is_dir, size, mime, object_key, sha256,
                              created_at, modified_at, trashed, narrowed)
    SELECT h.node_id, h.space_id, NEW.floor_at, 'gone', h.parent_id, h.name, h.is_dir, h.size, h.mime, NULL, NULL,
           h.created_at, h.modified_at, h.trashed, h.narrowed
    FROM node_history h
    WHERE h.space_id = NEW.space_id AND h.kind <> 'gone'
      AND h.id = (SELECT max(x.id) FROM node_history x WHERE x.node_id = h.node_id)
      AND NOT EXISTS (SELECT 1 FROM nodes n WHERE n.id = h.node_id);
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER history_spaces_restart;
DROP TRIGGER node_history_meta;
DROP TRIGGER history_blobs_node_gone;
DROP TRIGGER node_history_gone;
DROP TRIGGER node_history_trash;
DROP TRIGGER node_history_narrowed;
DROP TRIGGER node_history_move;
DROP TRIGGER node_history_content;
DROP TRIGGER node_history_create;
DROP INDEX history_blobs_node;
DROP INDEX history_blobs_age;
DROP INDEX history_blobs_released;
DROP TABLE history_blobs;
DROP INDEX node_history_key;
DROP INDEX node_history_root_out;
DROP INDEX node_history_at;
DROP INDEX node_history_prev;
DROP INDEX node_history_parent;
DROP INDEX node_history_node;
DROP TABLE node_history;
DROP TABLE history_spaces;
DROP TABLE history_settings;
