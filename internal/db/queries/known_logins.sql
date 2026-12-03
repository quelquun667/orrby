-- ListKnownLogins returns the user's most recent known logins, newest first.
-- name: ListKnownLogins :many
SELECT login_key, last_login_at FROM known_logins
WHERE user_id = sqlc.arg(user_id)
ORDER BY last_login_at DESC, login_key
LIMIT sqlc.arg(max_rows);

-- name: TouchKnownLogin :exec
INSERT INTO known_logins (user_id, login_key, last_login_at)
VALUES (sqlc.arg(user_id), sqlc.arg(login_key), sqlc.arg(now))
ON CONFLICT (user_id, login_key) DO UPDATE SET last_login_at = excluded.last_login_at;

-- TrimKnownLogins keeps only the user's keep most recent known logins whose
-- key starts with prefix ("net:" or "dev:"), leaving the other kind alone.
-- name: TrimKnownLogins :execrows
DELETE FROM known_logins
WHERE known_logins.user_id = sqlc.arg(user_id)
    AND substr(known_logins.login_key, 1, 4) = sqlc.arg(prefix)
    AND known_logins.login_key NOT IN (
        SELECT k.login_key FROM known_logins AS k
        WHERE k.user_id = sqlc.arg(user_id) AND substr(k.login_key, 1, 4) = sqlc.arg(prefix)
        ORDER BY k.last_login_at DESC, k.login_key
        LIMIT sqlc.arg(keep)
    );

-- DeleteOldKnownLogins deletes the known logins older than before, and those
-- dated after now (the clock went back).
-- name: DeleteOldKnownLogins :execrows
DELETE FROM known_logins WHERE last_login_at <= sqlc.arg(before) OR last_login_at > sqlc.arg(now);

-- DeleteUserKnownLogins forgets the user's known logins, except keep_key ('' to
-- keep none), when their password changes.
-- name: DeleteUserKnownLogins :execrows
DELETE FROM known_logins WHERE user_id = sqlc.arg(user_id) AND login_key <> sqlc.arg(keep_key);
