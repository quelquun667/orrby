-- +goose Up
-- When the session's person last proved it is them (#329): the sign-in
-- that opened it, a password change or two-step sign-in turned on or off
-- (the renewal of the session), or POST /auth/confirm. A sensitive action
-- asks again when it is older than 10 minutes (owner's decision,
-- 2026-12-02). Unix seconds; NULL for a session opened before this column,
-- which is not confirmed.
ALTER TABLE sessions ADD COLUMN confirmed_at INTEGER;

-- +goose Down
ALTER TABLE sessions DROP COLUMN confirmed_at;
