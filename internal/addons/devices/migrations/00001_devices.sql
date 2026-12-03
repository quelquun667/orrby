-- +goose Up
-- A device is one browser of an account, open on Orrby (#247). Its id is
-- a random UUID kept in the browser's localStorage. Times are Unix
-- milliseconds.
CREATE TABLE a_devices_devices (
    id           TEXT    PRIMARY KEY,
    owner_id     INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT    NOT NULL CHECK (name <> '' AND length(name) <= 60),
    created_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL
);
CREATE INDEX a_devices_by_owner ON a_devices_devices (owner_id, created_at);

-- A send is one file from a device to another of the same account. Its
-- file waits in the addon's own store (Host.Blobs, key "send-<id>") while
-- the send is uploading, pending or downloaded; a send that is over keeps
-- its row a day more, so a late action answers 410. Forgetting either
-- device deletes the send (the code deletes its file first).
CREATE TABLE a_devices_sends (
    id              TEXT    PRIMARY KEY,
    owner_id        INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    from_id         TEXT    NOT NULL REFERENCES a_devices_devices (id) ON DELETE CASCADE,
    to_id           TEXT    NOT NULL REFERENCES a_devices_devices (id) ON DELETE CASCADE,
    name            TEXT    NOT NULL CHECK (name <> '' AND length(name) <= 255),
    size            INTEGER NOT NULL CHECK (size >= 0),
    mime            TEXT    NOT NULL DEFAULT '' CHECK (length(mime) <= 255),
    state           TEXT    NOT NULL CHECK (state IN ('uploading', 'pending', 'downloaded', 'saved', 'declined', 'cancelled', 'expired')),
    created_at      INTEGER NOT NULL,
    expires_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    saved_node_id   TEXT,
    saved_name      TEXT,
    saved_parent_id TEXT,
    saved_space_id  INTEGER
);
CREATE INDEX a_devices_sends_to ON a_devices_sends (to_id, created_at);
CREATE INDEX a_devices_sends_from ON a_devices_sends (from_id, created_at);
CREATE INDEX a_devices_sends_by_expiry ON a_devices_sends (expires_at);

-- +goose Down
DROP TABLE a_devices_sends;
DROP TABLE a_devices_devices;
