-- The identifier of an event brought in by an import (the UID of its
-- iCalendar file), so that importing the same file again updates it
-- instead of adding it twice. NULL for an event written in Orrby: its
-- export names it "<id>@orrby". Only an addition: the events that exist
-- keep no uid, as before.

-- +goose Up
ALTER TABLE a_calendar_events ADD COLUMN uid TEXT CHECK (uid IS NULL OR length(CAST(uid AS BLOB)) <= 255);
CREATE UNIQUE INDEX a_calendar_by_uid ON a_calendar_events (owner_id, uid) WHERE uid IS NOT NULL;

-- +goose Down
DROP INDEX a_calendar_by_uid;
ALTER TABLE a_calendar_events DROP COLUMN uid;
