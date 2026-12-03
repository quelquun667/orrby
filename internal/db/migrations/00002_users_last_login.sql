-- When each user last logged in (Unix seconds, UTC); NULL until the first login.

-- +goose Up
ALTER TABLE users ADD COLUMN last_login_at INTEGER;

-- +goose Down
ALTER TABLE users DROP COLUMN last_login_at;
