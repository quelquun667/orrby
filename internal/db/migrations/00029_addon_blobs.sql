-- +goose Up
-- addon_blobs is the own store of objects of the addons (Host.Blobs, #247):
-- a file a person sent from one device to another waits here, outside
-- their files, in the storage of Orrby (local or S3). Each row counts in
-- the quota of owner_id (UsedBytes) until it is deleted, or until the
-- object becomes a file (SaveAs: moved is set first, so the object is not
-- queued for delete, and the node takes it over).
--
-- Deleting a row in any way (the addon's Delete, the erase of the addon,
-- the deletion of the account) queues its object in pending_blob_deletes,
-- through addon_blobs_delete_object; the cleanup deletes it after the
-- commit, and keeps any object that a node still names.
CREATE TABLE addon_blobs (
    addon_id   TEXT    NOT NULL,
    key        TEXT    NOT NULL,
    owner_id   INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    object_key TEXT    NOT NULL UNIQUE,
    size       INTEGER NOT NULL CHECK (size >= 0),
    sha256     TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    moved      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (addon_id, key)
) WITHOUT ROWID;

-- The sum of an account's objects, for its quota.
CREATE INDEX addon_blobs_by_owner ON addon_blobs (owner_id, size);

-- addon_blob_saves remembers the file SaveAs made of an object, so that a
-- save interrupted after the file was made (a stop before the addon wrote
-- it down) resumes: SaveAs again returns that file. The addon's Delete of
-- the key forgets it, a new Put under the key too.
CREATE TABLE addon_blob_saves (
    addon_id TEXT    NOT NULL,
    key      TEXT    NOT NULL,
    owner_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    node_id  TEXT    NOT NULL,
    PRIMARY KEY (addon_id, key)
) WITHOUT ROWID;

-- +goose StatementBegin
CREATE TRIGGER addon_blobs_delete_object AFTER DELETE ON addon_blobs
WHEN OLD.moved = 0
BEGIN
    INSERT OR IGNORE INTO pending_blob_deletes (object_key, since)
    VALUES (OLD.object_key, unixepoch());
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER addon_blobs_delete_object;
DROP TABLE addon_blob_saves;
DROP INDEX addon_blobs_by_owner;
DROP TABLE addon_blobs;
