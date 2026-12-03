-- User preferences (v0.2): one JSON value per account and key, kept on the
-- server so they follow the account from one device to another. The first
-- key is home.layout (the home page: template and blocks). A key is lower
-- case letters, digits and dots, up to 64 characters, starting with a
-- letter; a value is JSON text of at most 64 KiB, counted in bytes (a
-- preference, not a store). The rows go with their account. Only an addition.

-- +goose Up
CREATE TABLE user_prefs (
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    key        TEXT    NOT NULL
        CHECK (length(key) BETWEEN 1 AND 64 AND key GLOB '[a-z]*' AND key NOT GLOB '*[^a-z0-9.]*'),
    value      TEXT    NOT NULL CHECK (typeof(value) = 'text' AND length(CAST(value AS BLOB)) <= 65536 AND json_valid(value)),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch()),
    PRIMARY KEY (user_id, key)
) WITHOUT ROWID;

-- +goose Down
DROP TABLE user_prefs;
