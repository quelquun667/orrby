-- The size of a body in bytes of UTF-8, kept by the code that writes a note,
-- so that the per-account ceiling (notes.go: MaxNotesPerAccount and
-- MaxBytesPerAccount) is a sum over an index, not a read of every body.
-- Only additions: a column, an index, and the sizes of the notes that exist.

-- +goose Up
ALTER TABLE a_notes_notes ADD COLUMN body_bytes INTEGER NOT NULL DEFAULT 0;
UPDATE a_notes_notes SET body_bytes = length(CAST(body AS BLOB));
CREATE INDEX a_notes_notes_by_bytes ON a_notes_notes (owner_id, body_bytes);

-- +goose Down
DROP INDEX a_notes_notes_by_bytes;
ALTER TABLE a_notes_notes DROP COLUMN body_bytes;
