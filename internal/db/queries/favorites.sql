-- AddFavorite stars a node for a user; starring it again keeps the first
-- date.
-- name: AddFavorite :exec
INSERT INTO favorites (user_id, node_id, created_at) VALUES (sqlc.arg(user_id), sqlc.arg(node_id), sqlc.arg(created_at))
ON CONFLICT (user_id, node_id) DO NOTHING;

-- RemoveFavorite unstars a node; nothing happens when it was not starred.
-- name: RemoveFavorite :exec
DELETE FROM favorites WHERE user_id = sqlc.arg(user_id) AND node_id = sqlc.arg(node_id);

-- ListFavorites returns the nodes a user starred, trashed ones included,
-- newest star first. The caller judges which ones the user still reaches.
-- name: ListFavorites :many
SELECT sqlc.embed(nodes), favorites.created_at AS favorited_at
FROM favorites JOIN nodes ON nodes.id = favorites.node_id
WHERE favorites.user_id = sqlc.arg(user_id)
ORDER BY favorites.created_at DESC, nodes.id DESC;

-- FavoritesAmong returns those of a batch of node ids the user starred.
-- name: FavoritesAmong :many
SELECT node_id FROM favorites WHERE user_id = sqlc.arg(user_id) AND node_id IN (sqlc.slice(ids));
