-- Calendar sync (CalDAV, #68): a reminder becomes a calendar object
-- resource that phones and computers read and write.
--
-- ical is the text a device or an import wrote, kept byte for byte; NULL
-- for a reminder written in Orrby, whose text is generated from the
-- columns. The columns are then read from the text, never written beside
-- it. href is the resource's name in the collection; revision the sync
-- sequence of its last write. rule is the repeat rule Orrby understands
-- (JSON, '' for none or for a row written before 1.6, read from repeat
-- alone); rule_foreign the RRULE of a device Orrby does not understand,
-- as written; shape what the text holds that the columns do not show
-- (calobj.Shape in JSON, '' for none).
--
-- a_reminders_sync is the collection of each account: its epoch and
-- sequence (the sync token), the lowest sequence a token may still name
-- (floor), the zone of floating times and dates (home_tz), and the name,
-- colour and order a device set. a_reminders_gone keeps the names of the
-- reminders deleted, for the clients that synchronise.
--
-- Only additions: every reminder gets its uid ("<id>@orrby", as the export
-- always named it) and its name.

-- +goose Up
ALTER TABLE a_reminders_reminders ADD COLUMN ical TEXT CHECK (ical IS NULL OR length(CAST(ical AS BLOB)) <= 1048576);
ALTER TABLE a_reminders_reminders ADD COLUMN href TEXT CHECK (href IS NULL OR length(CAST(href AS BLOB)) BETWEEN 1 AND 255);
ALTER TABLE a_reminders_reminders ADD COLUMN revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE a_reminders_reminders ADD COLUMN rule TEXT NOT NULL DEFAULT '';
ALTER TABLE a_reminders_reminders ADD COLUMN rule_foreign TEXT NOT NULL DEFAULT '';
ALTER TABLE a_reminders_reminders ADD COLUMN shape TEXT NOT NULL DEFAULT '';
UPDATE a_reminders_reminders SET uid = id || '@orrby' WHERE uid IS NULL;
UPDATE a_reminders_reminders SET href = CASE
    WHEN length(CAST(uid AS BLOB)) <= 200 AND uid NOT GLOB '*[^A-Za-z0-9@._~-]*' THEN uid || '.ics'
    ELSE 'orrby-' || id || '.ics' END;
CREATE UNIQUE INDEX a_reminders_by_href ON a_reminders_reminders (owner_id, href) WHERE href IS NOT NULL;
CREATE INDEX a_reminders_by_revision ON a_reminders_reminders (owner_id, revision);
CREATE TABLE a_reminders_sync (
    owner_id INTEGER PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    epoch    TEXT    NOT NULL CHECK (length(epoch) = 8),
    seq      INTEGER NOT NULL DEFAULT 0,
    floor    INTEGER NOT NULL DEFAULT 0,
    home_tz  TEXT    NOT NULL DEFAULT '' CHECK (length(home_tz) <= 64),
    name     TEXT    NOT NULL DEFAULT '' CHECK (length(name) <= 100),
    colour   TEXT    NOT NULL DEFAULT '' CHECK (colour = '' OR length(colour) = 9),
    ordering INTEGER NOT NULL DEFAULT 0
);
INSERT INTO a_reminders_sync (owner_id, epoch)
    SELECT owner_id, lower(hex(randomblob(4))) FROM (SELECT DISTINCT owner_id FROM a_reminders_reminders);
CREATE TABLE a_reminders_gone (
    owner_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    href     TEXT    NOT NULL,
    seq      INTEGER NOT NULL,
    gone_at  INTEGER NOT NULL,
    PRIMARY KEY (owner_id, href)
);
CREATE INDEX a_reminders_gone_by_seq ON a_reminders_gone (owner_id, seq);

-- +goose Down
DROP INDEX a_reminders_gone_by_seq;
DROP TABLE a_reminders_gone;
DROP TABLE a_reminders_sync;
DROP INDEX a_reminders_by_revision;
DROP INDEX a_reminders_by_href;
ALTER TABLE a_reminders_reminders DROP COLUMN shape;
ALTER TABLE a_reminders_reminders DROP COLUMN rule_foreign;
ALTER TABLE a_reminders_reminders DROP COLUMN rule;
ALTER TABLE a_reminders_reminders DROP COLUMN revision;
ALTER TABLE a_reminders_reminders DROP COLUMN href;
ALTER TABLE a_reminders_reminders DROP COLUMN ical;
