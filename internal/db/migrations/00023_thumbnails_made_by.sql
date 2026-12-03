-- Who made a thumbnail (v0.2): NULL for Orrby itself, the id of an addon
-- otherwise (a video poster made by an addon). Erasing an addon removes the
-- thumbnails it made, and only those (index on made_by; the rows of Orrby
-- itself stay out of it). Not a foreign key to addons: SQLite cannot drop
-- a column that a foreign key names, and the Down section must. The id
-- follows the rule of addons.id. Only additions.

-- +goose Up
ALTER TABLE thumbnails ADD COLUMN made_by TEXT
    CHECK (made_by IS NULL OR (length(made_by) BETWEEN 2 AND 24 AND made_by GLOB '[a-z]*'
                               AND made_by NOT GLOB '*[^a-z0-9]*'));
CREATE INDEX thumbnails_made_by ON thumbnails (made_by) WHERE made_by IS NOT NULL;

-- Down first erases the thumbnails an addon made (the trigger
-- thumbnails_delete_object queues their files for erasure): without the
-- column they would pass for Orrby's own after a new Up.

-- +goose Down
DELETE FROM thumbnails WHERE made_by IS NOT NULL;
DROP INDEX thumbnails_made_by;
ALTER TABLE thumbnails DROP COLUMN made_by;
