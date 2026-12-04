-- The identity a note brought from an import (issue #8): the "id" of its
-- Markdown header, so that importing the same file again updates the note
-- instead of doubling it. A note written here has none: its export names it
-- "<id>@orrby". Unique per account where it is set.
--
-- Only additions: a column that may be null, and its index.

-- +goose Up
ALTER TABLE a_notes_notes ADD COLUMN uid TEXT;
CREATE UNIQUE INDEX a_notes_notes_by_uid ON a_notes_notes (owner_id, uid) WHERE uid IS NOT NULL;

-- +goose Down
DROP INDEX a_notes_notes_by_uid;
ALTER TABLE a_notes_notes DROP COLUMN uid;
