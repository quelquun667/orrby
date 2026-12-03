-- name: GetUserTOTP :one
SELECT * FROM user_totp WHERE user_id = ?;

-- name: CreateUserTOTP :exec
INSERT INTO user_totp (user_id, last_step) VALUES (?, ?);

-- UseTOTPStep records step as the last one accepted, only if it is later
-- than the one recorded: 0 rows means the step was used already.
-- name: UseTOTPStep :execrows
UPDATE user_totp SET last_step = sqlc.arg(step)
WHERE user_id = sqlc.arg(user_id) AND last_step < sqlc.arg(step);

-- name: DeleteUserTOTP :execrows
DELETE FROM user_totp WHERE user_id = ?;

-- name: ListUnusedRecoveryCodes :many
SELECT id, code_hash FROM user_recovery_codes WHERE user_id = ? AND used_at IS NULL ORDER BY id;

-- name: CountUnusedRecoveryCodes :one
SELECT count(*) FROM user_recovery_codes WHERE user_id = ? AND used_at IS NULL;

-- name: AddRecoveryCode :exec
INSERT INTO user_recovery_codes (user_id, code_hash) VALUES (?, ?);

-- UseRecoveryCode marks a code used, only if it is unused: 0 rows means it
-- was used already.
-- name: UseRecoveryCode :execrows
UPDATE user_recovery_codes SET used_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id) AND used_at IS NULL;

-- name: DeleteRecoveryCodes :exec
DELETE FROM user_recovery_codes WHERE user_id = ?;

-- name: ListTwoFactorUserIDs :many
SELECT user_id FROM user_totp ORDER BY user_id;
