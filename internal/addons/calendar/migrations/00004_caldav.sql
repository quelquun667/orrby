-- Calendar sync (CalDAV, #68). An event a device or an import wrote keeps
-- its text (ical), byte for byte; its columns are drawn from that text. An
-- event written in Orrby has no text (NULL): it is generated from the
-- columns when asked. href is the name of the event in its collection,
-- revision the seq of the collection at its last write. rule is the repeat
-- rule (recur.Rule in JSON, '' for the rows before 1.6: the repeat column
-- alone), rule_foreign the RRULE of a device outside the subset Orrby
-- shows, last_end_at the end of the last occurrence (NULL: no known end),
-- shape what Orrby does not show of the text (calobj.Shape in JSON),
-- read_tz the zone its columns were drawn in from that text: the
-- collection's zone at that write, kept so that a later zone of the
-- collection does not read the same text otherwise ('' for none: UTC).
--
-- a_calendar_sync holds, per account, the collection: its epoch (drawn
-- again when the Calendar is erased and added back), its seq, the floor of
-- the sync tokens still valid, the zone of floating times and whole days
-- (home_tz), and the name, colour and order a device set. a_calendar_gone
-- holds the traces of the deletions, for sync-collection.
--
-- Only additions: the UPDATEs fill new columns and uid (NULL until now).

-- +goose Up
ALTER TABLE a_calendar_events ADD COLUMN ical TEXT CHECK (ical IS NULL OR length(CAST(ical AS BLOB)) <= 1048576);
ALTER TABLE a_calendar_events ADD COLUMN href TEXT CHECK (href IS NULL OR length(CAST(href AS BLOB)) BETWEEN 1 AND 255);
ALTER TABLE a_calendar_events ADD COLUMN revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE a_calendar_events ADD COLUMN rule TEXT NOT NULL DEFAULT '';
ALTER TABLE a_calendar_events ADD COLUMN rule_foreign TEXT NOT NULL DEFAULT '';
ALTER TABLE a_calendar_events ADD COLUMN last_end_at INTEGER;
ALTER TABLE a_calendar_events ADD COLUMN shape TEXT NOT NULL DEFAULT '';
ALTER TABLE a_calendar_events ADD COLUMN read_tz TEXT NOT NULL DEFAULT '' CHECK (length(read_tz) <= 64);
UPDATE a_calendar_events SET uid = id || '@orrby' WHERE uid IS NULL;
UPDATE a_calendar_events SET href = CASE
    WHEN length(CAST(uid AS BLOB)) <= 200 AND uid NOT GLOB '*[^A-Za-z0-9@._~-]*' THEN uid || '.ics'
    ELSE 'orrby-' || id || '.ics' END;
UPDATE a_calendar_events SET last_end_at = end_at WHERE repeat = 'none';
CREATE UNIQUE INDEX a_calendar_by_href ON a_calendar_events (owner_id, href) WHERE href IS NOT NULL;
CREATE INDEX a_calendar_by_revision ON a_calendar_events (owner_id, revision);
CREATE TABLE a_calendar_sync (
    owner_id INTEGER PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    epoch    TEXT    NOT NULL CHECK (length(epoch) = 8),
    seq      INTEGER NOT NULL DEFAULT 0,
    floor    INTEGER NOT NULL DEFAULT 0,
    home_tz  TEXT    NOT NULL DEFAULT '' CHECK (length(home_tz) <= 64),
    name     TEXT    NOT NULL DEFAULT '' CHECK (length(name) <= 100),
    colour   TEXT    NOT NULL DEFAULT '' CHECK (colour = '' OR length(colour) = 9),
    ordering INTEGER NOT NULL DEFAULT 0
);
INSERT INTO a_calendar_sync (owner_id, epoch)
    SELECT owner_id, lower(hex(randomblob(4))) FROM (SELECT DISTINCT owner_id FROM a_calendar_events);
CREATE TABLE a_calendar_gone (
    owner_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    href     TEXT    NOT NULL,
    seq      INTEGER NOT NULL,
    gone_at  INTEGER NOT NULL,
    PRIMARY KEY (owner_id, href)
);
CREATE INDEX a_calendar_gone_by_seq ON a_calendar_gone (owner_id, seq);

-- +goose Down
DROP INDEX a_calendar_gone_by_seq;
DROP TABLE a_calendar_gone;
DROP TABLE a_calendar_sync;
DROP INDEX a_calendar_by_revision;
DROP INDEX a_calendar_by_href;
ALTER TABLE a_calendar_events DROP COLUMN read_tz;
ALTER TABLE a_calendar_events DROP COLUMN shape;
ALTER TABLE a_calendar_events DROP COLUMN last_end_at;
ALTER TABLE a_calendar_events DROP COLUMN rule_foreign;
ALTER TABLE a_calendar_events DROP COLUMN rule;
ALTER TABLE a_calendar_events DROP COLUMN revision;
ALTER TABLE a_calendar_events DROP COLUMN href;
ALTER TABLE a_calendar_events DROP COLUMN ical;
