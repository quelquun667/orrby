-- name: GetSecret :one
SELECT value FROM secrets WHERE name = ?;

-- name: PutSecret :exec
INSERT INTO secrets (name, value, updated_at) VALUES (?, ?, unixepoch())
ON CONFLICT (name) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at;

-- name: DeleteSecret :execrows
DELETE FROM secrets WHERE name = ?;

-- name: DeleteAllSecrets :exec
DELETE FROM secrets;

-- name: CountSecrets :one
-- The secrets callers stored, without the store's own (names starting with "_").
SELECT count(*) FROM secrets WHERE substr(name, 1, 1) <> '_';

-- name: ListSealedSecrets :many
SELECT name, value FROM secrets WHERE substr(name, 1, 1) <> '_' ORDER BY name;

-- name: ListSecrets :many
SELECT name, updated_at FROM secrets
WHERE substr(name, 1, length(CAST(sqlc.arg(prefix) AS TEXT))) = CAST(sqlc.arg(prefix) AS TEXT)
  AND substr(name, 1, 1) <> '_'
ORDER BY name;

-- name: DeleteSecretsByPrefix :execrows
DELETE FROM secrets
WHERE substr(name, 1, length(CAST(sqlc.arg(prefix) AS TEXT))) = CAST(sqlc.arg(prefix) AS TEXT)
  AND substr(name, 1, 1) <> '_';
