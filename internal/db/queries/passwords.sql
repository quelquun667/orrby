-- The password rules (migration 00032, the passwords issue #275).

-- ListPasswordSettings gives the keys of both rules (password_accounts_*,
-- password_links_*) and password_flag_outside_rule.
-- name: ListPasswordSettings :many
SELECT key, value FROM settings WHERE key GLOB 'password_*' ORDER BY key;

-- SetUserPasswordHashNow sets a new password: when, and that it follows the
-- rule (it was checked before).
-- name: SetUserPasswordHashNow :execrows
UPDATE users SET password_hash = @password_hash, password_changed_at = @changed_at,
    password_outside_rule_at = NULL
WHERE id = @id;

-- SetOwnPasswordHash is one's own change (POST /account/password): the new
-- password is written only while the hash its current password was checked
-- against is still in place, so of two changes at once only one wins.
-- name: SetOwnPasswordHash :execrows
UPDATE users SET password_hash = @password_hash, password_changed_at = @changed_at,
    password_outside_rule_at = NULL
WHERE id = @id AND password_hash = @checked_hash;

-- MarkPasswordOutsideRule records, at sign-in, that the password no longer
-- follows the rule; the first date is kept. Only while the checked hash is
-- still in place: a sign-in during a change never flags the new password.
-- name: MarkPasswordOutsideRule :exec
UPDATE users SET password_outside_rule_at = coalesce(password_outside_rule_at, @at)
WHERE id = @id AND password_hash = @checked_hash;

-- ClearPasswordOutsideRule: the password follows the rule again (the rule
-- was relaxed); only while the checked hash is still in place.
-- name: ClearPasswordOutsideRule :exec
UPDATE users SET password_outside_rule_at = NULL WHERE id = @id AND password_hash = @checked_hash;
