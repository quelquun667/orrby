-- +goose Up
-- What a task reports at its end, as JSON: the summary of an import of a
-- whole archive (POST /account/import), what was added, updated, left
-- unchanged or skipped in each part. NULL for the kinds that report
-- nothing but their output file.
ALTER TABLE tasks ADD COLUMN result TEXT;

-- +goose Down
ALTER TABLE tasks DROP COLUMN result;
