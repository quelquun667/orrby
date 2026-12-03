-- Personal API tokens (migration 00032, the tokens issue #276). The token
-- is never stored, only its SHA-256. Dates are Unix seconds.

-- name: CreateAPIToken :one
INSERT INTO api_tokens (user_id, name, token_hash, scope, created_at, expires_at)
VALUES (@user_id, @name, @token_hash, @scope, @created_at, @expires_at)
RETURNING *;

-- GetAPITokenByHash finds a token and its account, whatever its state: the
-- caller checks the expiry, the revocation and the account (disabled).
-- name: GetAPITokenByHash :one
SELECT t.*, u.username, u.disabled, u.is_admin
FROM api_tokens t JOIN users u ON u.id = t.user_id
WHERE t.token_hash = ?;

-- name: ListAPITokensOfUser :many
SELECT * FROM api_tokens WHERE user_id = ? ORDER BY id DESC;

-- ListAPITokens gives everyone's tokens, for an administrator.
-- name: ListAPITokens :many
SELECT t.*, u.username FROM api_tokens t JOIN users u ON u.id = t.user_id ORDER BY t.id DESC;

-- RevokeAPIToken revokes one of the person's own tokens, once.
-- name: RevokeAPIToken :execrows
UPDATE api_tokens SET revoked_at = @revoked_at
WHERE id = @id AND user_id = @user_id AND revoked_at IS NULL;

-- RevokeAnyAPIToken revokes anyone's token, once, for an administrator.
-- name: RevokeAnyAPIToken :execrows
UPDATE api_tokens SET revoked_at = @revoked_at WHERE id = @id AND revoked_at IS NULL;

-- TouchAPIToken records a use, at most once a minute per token, so that a
-- busy client does not write at every request.
-- name: TouchAPIToken :exec
UPDATE api_tokens SET last_used_at = @used_at
WHERE id = @id AND (last_used_at IS NULL OR last_used_at <= @used_at - 60);

-- RevokeAPITokensOfUser revokes every token of an account still valid: a
-- reset by an administrator, a disabled account, a change of one's own
-- password (owner's decision, 2026-11-25).
-- name: RevokeAPITokensOfUser :execrows
UPDATE api_tokens SET revoked_at = @revoked_at WHERE user_id = @user_id AND revoked_at IS NULL;

-- PurgeAPITokens deletes the tokens expired or revoked before @before_at
-- (the hourly clean-up passes now minus 30 days: a dead token stays shown
-- 30 days; owner's decision, 2026-11-25).
-- name: PurgeAPITokens :execrows
DELETE FROM api_tokens
WHERE expires_at < @before_at OR (revoked_at IS NOT NULL AND revoked_at < @before_at);
