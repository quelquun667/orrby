-- Which trashing put a node in the trash: every node one DELETE /nodes/{id}
-- trashes gets the same random id, and restoring the top one brings back
-- exactly those. deleted_at, in seconds, cannot tell apart two trashings of
-- the same second. NULL for live nodes.

-- +goose Up
ALTER TABLE nodes ADD COLUMN trash_batch TEXT;
-- What was trashed before: one batch per second, as deleted_at grouped them.
UPDATE nodes SET trash_batch = 'legacy-' || deleted_at WHERE deleted_at IS NOT NULL;

-- +goose Down
ALTER TABLE nodes DROP COLUMN trash_batch;
