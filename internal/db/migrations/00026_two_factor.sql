-- Two-step sign-in (issue #203). An account has two-step sign-in while it
-- has a user_totp row; its TOTP secret is in the secrets vault (name
-- user.<id>.totp.key), never here. last_step is the last time step a code was
-- accepted for: a code of that step or an earlier one is refused, so no
-- code works twice. Recovery codes are stored hashed (SHA-256 of the code,
-- bound to the user); used_at is set when one is used. Only additions.

-- +goose Up
CREATE TABLE user_totp (
    user_id    INTEGER PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    enabled_at INTEGER NOT NULL DEFAULT (unixepoch()),
    last_step  INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE user_recovery_codes (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id   INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    code_hash BLOB    NOT NULL CHECK (length(code_hash) = 32),
    used_at   INTEGER,
    UNIQUE (user_id, code_hash)
);

-- +goose Down
DROP TABLE user_recovery_codes;
DROP TABLE user_totp;
