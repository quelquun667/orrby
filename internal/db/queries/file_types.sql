-- File type rules (migration 00032, the quotas issue #274). The table is
-- small: the decision reads it whole and is a pure function.

-- name: ListFileTypeRules :many
SELECT * FROM file_type_rules ORDER BY scope, group_id, space_id, kind, pattern;

-- name: CreateFileTypeRule :one
INSERT INTO file_type_rules (scope, group_id, space_id, kind, pattern, effect, created_at)
VALUES (@scope, sqlc.narg('group_id'), sqlc.narg('space_id'), @kind, @pattern, @effect, @created_at)
RETURNING *;

-- name: DeleteFileTypeRule :execrows
DELETE FROM file_type_rules WHERE id = ?;
