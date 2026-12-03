-- Favorites (v0.2): the files and folders a user starred. A favorite goes
-- with its user and with its node deleted for good; a trashed node keeps it
-- (the list hides it until it is restored). Only an addition.

-- +goose Up
CREATE TABLE favorites (
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    node_id    TEXT    NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    PRIMARY KEY (user_id, node_id)
) WITHOUT ROWID;
CREATE INDEX favorites_node ON favorites (node_id);

-- +goose Down
DROP TABLE favorites;
