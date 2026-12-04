-- The identifier of a reminder brought in by an import (the UID of its
-- iCalendar to-do), so that importing the same file again updates it
-- instead of adding it twice. NULL for a reminder written in Orrby: its
-- export names it "<id>@orrby". Only an addition: the reminders that exist
-- keep no uid, as before.

-- +goose Up
ALTER TABLE a_reminders_reminders ADD COLUMN uid TEXT CHECK (uid IS NULL OR length(CAST(uid AS BLOB)) <= 255);
CREATE UNIQUE INDEX a_reminders_by_uid ON a_reminders_reminders (owner_id, uid) WHERE uid IS NOT NULL;

-- +goose Down
DROP INDEX a_reminders_by_uid;
ALTER TABLE a_reminders_reminders DROP COLUMN uid;
