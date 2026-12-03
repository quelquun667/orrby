-- The files drop links received (v0.5, issue #246). Only additions.
--
-- One row per file that arrived through a drop link, written in the
-- transaction that creates its node (the same one that counts it in
-- share_links.files_received): the link, the tus upload it came from (so
-- that a visitor whose last answer was lost learns it finished, and only
-- under the same link), the node, what the visitor typed in "Your name"
-- (trimmed, at most 80 characters, NULL when empty), the size and the date
-- (Unix seconds).
--
-- link_id and node_id carry no foreign key on purpose, as share_links does:
-- a node deleted for good leaves the row, and the owner's list shows it
-- without its file.

-- +goose Up
CREATE TABLE link_received (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    link_id       INTEGER NOT NULL,
    upload_id     TEXT    NOT NULL UNIQUE,
    node_id       TEXT    NOT NULL,
    uploader_name TEXT,
    size          INTEGER NOT NULL CHECK (size >= 0),
    received_at   INTEGER NOT NULL
);

-- The owner's list of one link, newest first.
CREATE INDEX link_received_link ON link_received (link_id, id);

-- +goose Down
DROP TABLE link_received;
