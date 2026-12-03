-- Bookkeeping that keeps uploads and stored objects in step across crashes,
-- lost responses and a storage (S3) that is down (internal/api/upload.go,
-- files.go).

-- +goose Up

-- finished_uploads remembers, for 7 days, the tus uploads that became a
-- node, so a client whose last response was lost (a long transfer to S3, a
-- restart between the node's commit and the upload's deletion) learns that
-- its upload finished instead of 404, and does not send the file again.
-- Written in the transaction that creates the node.
CREATE TABLE finished_uploads (
    upload_id   TEXT    PRIMARY KEY,
    user_id     INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    node_id     TEXT    NOT NULL,
    size        INTEGER NOT NULL CHECK (size >= 0),
    finished_at INTEGER NOT NULL
) WITHOUT ROWID;

CREATE INDEX finished_uploads_finished_at ON finished_uploads (finished_at);

-- upload_intents names the object a finish is about to store, written
-- before the bytes are sent and deleted in the transaction that creates the
-- node: a crash between the two leaves a row whose object nothing points to,
-- which the cleanup deletes from the storage.
CREATE TABLE upload_intents (
    object_key TEXT    PRIMARY KEY,
    upload_id  TEXT    NOT NULL,
    since      INTEGER NOT NULL
) WITHOUT ROWID;

-- pending_blob_deletes lists the objects whose nodes are gone but that may
-- still be in the storage: written in the transaction that deletes the
-- nodes, deleted once the object is. The cleanup tries them again every
-- hour, so a crash or a storage that is down leaves no object behind.
CREATE TABLE pending_blob_deletes (
    object_key TEXT    PRIMARY KEY,
    since      INTEGER NOT NULL
) WITHOUT ROWID;

-- Lookups by key, for the check that no node or thumbnail still points to
-- an object before deleting it.
CREATE INDEX nodes_object_key ON nodes (object_key) WHERE object_key IS NOT NULL;
CREATE INDEX thumbnails_object_key ON thumbnails (object_key);

-- +goose Down
DROP INDEX thumbnails_object_key;
DROP INDEX nodes_object_key;
DROP TABLE pending_blob_deletes;
DROP TABLE upload_intents;
DROP INDEX finished_uploads_finished_at;
DROP TABLE finished_uploads;
