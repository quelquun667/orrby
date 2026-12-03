-- CreateSession stores a new session; confirmed_at is the time of the
-- sign-in that opens it (#329), NULL for none.
-- name: CreateSession :one
INSERT INTO sessions (user_id, token_hash, expires_at, user_agent, ip, device_key, confirmed_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- ConfirmSession records that the person of the live session with
-- token_hash proved it is them at confirmed_at (POST /auth/confirm, #329),
-- now. No row:
-- the session has ended.
-- name: ConfirmSession :execrows
UPDATE sessions SET confirmed_at = sqlc.arg(confirmed_at)
WHERE token_hash = sqlc.arg(token_hash) AND expires_at > sqlc.arg(now);

-- name: SetSessionDeviceKey :exec
UPDATE sessions SET device_key = sqlc.arg(device_key) WHERE token_hash = sqlc.arg(token_hash);

-- GetSessionByTokenHash returns the session only while it has not expired.
-- name: GetSessionByTokenHash :one
SELECT * FROM sessions WHERE token_hash = sqlc.arg(token_hash) AND expires_at > sqlc.arg(now);

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash = ?;

-- name: DeleteUserSessions :execrows
DELETE FROM sessions WHERE user_id = ?;

-- DeleteOtherUserSessions deletes the user's sessions except the one with
-- keep_token_hash (the caller's own).
-- name: DeleteOtherUserSessions :execrows
DELETE FROM sessions WHERE user_id = sqlc.arg(user_id) AND token_hash != sqlc.arg(keep_token_hash);

-- name: DeleteExpiredSessions :execrows
DELETE FROM sessions WHERE expires_at <= sqlc.arg(now);

-- ReplaceSession copies the live session with old_token_hash under
-- new_token_hash (#329): same account, expiry, creation time and device.
-- The caller then deletes the old one, in the same transaction. The copy is
-- confirmed at confirmed_at, which the caller gives (#329: the later of the
-- old one's and the password typed for the change; NULL for none).
-- name: ReplaceSession :one
INSERT INTO sessions (user_id, token_hash, expires_at, created_at, user_agent, ip, device_key, confirmed_at)
SELECT old.user_id, sqlc.arg(new_token_hash), old.expires_at, old.created_at, old.user_agent, old.ip, old.device_key, sqlc.arg(confirmed_at)
FROM sessions AS old WHERE old.token_hash = sqlc.arg(old_token_hash) AND old.expires_at > sqlc.arg(now)
RETURNING *;
