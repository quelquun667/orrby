-- Places a user logged in from with the right password, for the per-username
-- login limit (issue #86): an attempt from one of them, seen in the last 60
-- days, does not count in that limit and is not refused by it. login_key is
-- "net:" and the hex HMAC-SHA256 of the client's network (IPv4 address or
-- IPv6 /64) under the random setting known_login_salt, so no address is
-- stored, or "dev:" and the hex SHA-256 of a device token kept in a cookie. Only a successful login
-- or an open session writes a row; the server keeps at most 20 networks and
-- 10 devices per user, and deletes rows older than 60 days.

-- +goose Up
CREATE TABLE known_logins (
    user_id       INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    login_key     TEXT    NOT NULL CHECK (substr(login_key, 1, 4) IN ('net:', 'dev:') AND length(login_key) > 4),
    last_login_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, login_key)
) WITHOUT ROWID;

CREATE INDEX known_logins_last_login ON known_logins (last_login_at);

-- The device key ("dev:...") of the device a session was opened or last
-- refreshed with, '' if unknown: a user who changes their own password keeps
-- that device known (the device cookie is not sent to the admin routes).
ALTER TABLE sessions ADD COLUMN device_key TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE sessions DROP COLUMN device_key;
DROP TABLE known_logins;
