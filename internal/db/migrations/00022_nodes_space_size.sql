-- The largest files of a space (v0.2, Storage page): the live files of each
-- space by size, largest first. Folders and trashed files stay out of the
-- index, which keeps it to the rows the page reads. Only an addition.

-- +goose Up
CREATE INDEX nodes_space_size ON nodes (space_id, size DESC) WHERE is_dir = 0 AND deleted_at IS NULL;

-- +goose Down
DROP INDEX nodes_space_size;
