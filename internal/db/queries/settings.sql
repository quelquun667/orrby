-- name: GetSetting :one
SELECT value FROM settings WHERE key = ?;

-- name: SetSetting :exec
INSERT INTO settings (key, value) VALUES (?, ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value;

-- DeleteSetting removes a key, which then reads as its default (a setting
-- of the teams back to "none", such as quota_default_bytes).
-- name: DeleteSetting :execrows
DELETE FROM settings WHERE key = ?;
