-- Several calendars per account (1.9.0), each shared with accounts and
-- groups through the core (addon_shares). A calendar's id is drawn at
-- random (1 to 2^53 - 1) and never reused. legacy marks the calendar of
-- before 1.9.0: one per account at most; it keeps the CalDAV address
-- ".../events/" and the epoch, seq and floor of a_calendar_sync, so that a
-- device synced before the update sees nothing change. colour is the web
-- palette's name, dav_colour the "#RRGGBBAA" a device set ('' for none);
-- name '' is the default name, for the legacy calendar only.
--
-- An event's calendar_id names its calendar and its owner_id stays the
-- calendar's owner, whoever wrote it: the ceilings and the cascade on users
-- are unchanged. calendar_id has no foreign key, on purpose: SQLite cannot
-- drop a column of a foreign key (Down). The triggers below refuse an event
-- without its calendar or of another owner, and delete a calendar's events
-- with it.
--
-- a_calendar_removed holds the traces of deletions per calendar;
-- a_calendar_views what each person chose for a calendar they see (hidden,
-- their colour, their order). a_calendar_sync and a_calendar_gone are out of
-- service: emptied here, kept only because migrations only add.
--
-- +goose Up
CREATE TABLE a_calendar_calendars (
    id         INTEGER PRIMARY KEY,
    owner_id   INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    legacy     INTEGER NOT NULL DEFAULT 0 CHECK (legacy IN (0, 1)),
    name       TEXT    NOT NULL DEFAULT '' CHECK (length(name) <= 100 AND (legacy = 1 OR name <> '')),
    colour     TEXT    NOT NULL DEFAULT 'teal' CHECK (length(colour) <= 16),
    dav_colour TEXT    NOT NULL DEFAULT '' CHECK (dav_colour = '' OR length(dav_colour) = 9),
    ordering   INTEGER NOT NULL DEFAULT 0,
    epoch      TEXT    NOT NULL CHECK (length(epoch) = 8),
    seq        INTEGER NOT NULL DEFAULT 0,
    floor      INTEGER NOT NULL DEFAULT 0,
    home_tz    TEXT    NOT NULL DEFAULT '' CHECK (length(home_tz) <= 64),
    created_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX a_calendar_calendars_legacy ON a_calendar_calendars (owner_id) WHERE legacy = 1;
CREATE INDEX a_calendar_calendars_by_owner ON a_calendar_calendars (owner_id, ordering, id);

-- 1. A legacy calendar per collection of before, its sync state copied;
--    then one, with a new epoch, per account with events and no collection.
INSERT INTO a_calendar_calendars (id, owner_id, legacy, name, colour, dav_colour, ordering,
                                  epoch, seq, floor, home_tz, created_at)
    SELECT 1 + (random() & 9007199254740991) % 9007199254740991, owner_id, 1, name, 'teal', colour, ordering,
           epoch, seq, floor, home_tz, CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    FROM a_calendar_sync;
INSERT INTO a_calendar_calendars (id, owner_id, legacy, epoch, created_at)
    SELECT 1 + (random() & 9007199254740991) % 9007199254740991, owner_id, 1, lower(hex(randomblob(4))),
           CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    FROM (SELECT DISTINCT owner_id FROM a_calendar_events
          WHERE owner_id NOT IN (SELECT owner_id FROM a_calendar_sync));

-- 2. Each event and each changed occurrence in its owner's legacy calendar.
ALTER TABLE a_calendar_events ADD COLUMN calendar_id INTEGER;
ALTER TABLE a_calendar_exceptions ADD COLUMN calendar_id INTEGER;
UPDATE a_calendar_events SET calendar_id =
    (SELECT c.id FROM a_calendar_calendars c WHERE c.owner_id = a_calendar_events.owner_id AND c.legacy = 1);
UPDATE a_calendar_exceptions SET calendar_id =
    (SELECT e.calendar_id FROM a_calendar_events e WHERE e.id = a_calendar_exceptions.event_id);

-- 3. The traces of deletions, under the legacy calendar.
CREATE TABLE a_calendar_removed (
    calendar_id INTEGER NOT NULL REFERENCES a_calendar_calendars (id) ON DELETE CASCADE,
    href        TEXT    NOT NULL,
    seq         INTEGER NOT NULL,
    gone_at     INTEGER NOT NULL,
    PRIMARY KEY (calendar_id, href)
) WITHOUT ROWID;
CREATE INDEX a_calendar_removed_by_seq ON a_calendar_removed (calendar_id, seq);
INSERT INTO a_calendar_removed (calendar_id, href, seq, gone_at)
    SELECT c.id, g.href, g.seq, g.gone_at
    FROM a_calendar_gone g JOIN a_calendar_calendars c ON c.owner_id = g.owner_id AND c.legacy = 1;

CREATE TABLE a_calendar_views (
    user_id     INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    calendar_id INTEGER NOT NULL REFERENCES a_calendar_calendars (id) ON DELETE CASCADE,
    hidden      INTEGER NOT NULL DEFAULT 0 CHECK (hidden IN (0, 1)),
    colour      TEXT    NOT NULL DEFAULT '' CHECK (length(colour) <= 16),
    dav_colour  TEXT    NOT NULL DEFAULT '' CHECK (dav_colour = '' OR length(dav_colour) = 9),
    ordering    INTEGER,
    PRIMARY KEY (user_id, calendar_id)
) WITHOUT ROWID;
CREATE INDEX a_calendar_views_by_calendar ON a_calendar_views (calendar_id);

-- 4. The indexes per calendar, then the two unique ones per account go: one
--    UID may live in two calendars (RFC 4791, 5.3.2.1).
CREATE INDEX a_calendar_by_calendar_start ON a_calendar_events (calendar_id, repeat, start_at, id);
CREATE INDEX a_calendar_by_calendar_revision ON a_calendar_events (calendar_id, revision);
CREATE UNIQUE INDEX a_calendar_by_calendar_href ON a_calendar_events (calendar_id, href) WHERE href IS NOT NULL;
CREATE UNIQUE INDEX a_calendar_by_calendar_uid ON a_calendar_events (calendar_id, uid) WHERE uid IS NOT NULL;
CREATE INDEX a_calendar_exceptions_by_calendar ON a_calendar_exceptions (calendar_id, start_at);
DROP INDEX a_calendar_by_href;
DROP INDEX a_calendar_by_uid;

-- The rules of calendar_id, kept by the database.
-- +goose StatementBegin
CREATE TRIGGER a_calendar_events_calendar_bi BEFORE INSERT ON a_calendar_events
WHEN NEW.calendar_id IS NULL OR NOT EXISTS
    (SELECT 1 FROM a_calendar_calendars c WHERE c.id = NEW.calendar_id AND c.owner_id = NEW.owner_id)
BEGIN
    SELECT RAISE(ABORT, 'calendar: an event belongs to a calendar of its owner');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER a_calendar_events_calendar_bu BEFORE UPDATE OF calendar_id, owner_id ON a_calendar_events
WHEN NEW.calendar_id IS NULL OR NOT EXISTS
    (SELECT 1 FROM a_calendar_calendars c WHERE c.id = NEW.calendar_id AND c.owner_id = NEW.owner_id)
BEGIN
    SELECT RAISE(ABORT, 'calendar: an event belongs to a calendar of its owner');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER a_calendar_exceptions_calendar_bi BEFORE INSERT ON a_calendar_exceptions
WHEN NEW.calendar_id IS NOT (SELECT e.calendar_id FROM a_calendar_events e WHERE e.id = NEW.event_id)
BEGIN
    SELECT RAISE(ABORT, 'calendar: an exception is in the calendar of its event');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER a_calendar_exceptions_calendar_bu BEFORE UPDATE OF calendar_id, event_id ON a_calendar_exceptions
WHEN NEW.calendar_id IS NOT (SELECT e.calendar_id FROM a_calendar_events e WHERE e.id = NEW.event_id)
BEGIN
    SELECT RAISE(ABORT, 'calendar: an exception is in the calendar of its event');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER a_calendar_calendars_owner_bu BEFORE UPDATE OF owner_id ON a_calendar_calendars
WHEN NEW.owner_id IS NOT OLD.owner_id
BEGIN
    SELECT RAISE(ABORT, 'calendar: the owner of a calendar does not change');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER a_calendar_events_moved AFTER UPDATE OF calendar_id ON a_calendar_events
BEGIN
    UPDATE a_calendar_exceptions SET calendar_id = NEW.calendar_id WHERE event_id = NEW.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER a_calendar_calendars_ad AFTER DELETE ON a_calendar_calendars
BEGIN
    DELETE FROM a_calendar_events WHERE calendar_id = OLD.id;
END;
-- +goose StatementEnd

-- 5. Out of service.
DELETE FROM a_calendar_gone;
DELETE FROM a_calendar_sync;

-- +goose Down
-- Only for the tests: the events of the calendars other than legacy are
-- lost, and an account whose legacy calendar was deleted loses all its
-- events and its sync state (a person goes back through the copy of the
-- database made before the migration, #29).
INSERT INTO a_calendar_sync (owner_id, epoch, seq, floor, home_tz, name, colour, ordering)
    SELECT owner_id, epoch, seq, floor, home_tz, name, dav_colour, ordering FROM a_calendar_calendars WHERE legacy = 1;
INSERT INTO a_calendar_gone (owner_id, href, seq, gone_at)
    SELECT c.owner_id, r.href, r.seq, r.gone_at
    FROM a_calendar_removed r JOIN a_calendar_calendars c ON c.id = r.calendar_id AND c.legacy = 1;
DROP TRIGGER a_calendar_calendars_ad;
DROP TRIGGER a_calendar_events_moved;
DROP TRIGGER a_calendar_calendars_owner_bu;
DROP TRIGGER a_calendar_exceptions_calendar_bu;
DROP TRIGGER a_calendar_exceptions_calendar_bi;
DROP TRIGGER a_calendar_events_calendar_bu;
DROP TRIGGER a_calendar_events_calendar_bi;
DELETE FROM a_calendar_events WHERE calendar_id NOT IN (SELECT id FROM a_calendar_calendars WHERE legacy = 1);
DROP INDEX a_calendar_exceptions_by_calendar;
DROP INDEX a_calendar_by_calendar_uid;
DROP INDEX a_calendar_by_calendar_href;
DROP INDEX a_calendar_by_calendar_revision;
DROP INDEX a_calendar_by_calendar_start;
CREATE UNIQUE INDEX a_calendar_by_uid ON a_calendar_events (owner_id, uid) WHERE uid IS NOT NULL;
CREATE UNIQUE INDEX a_calendar_by_href ON a_calendar_events (owner_id, href) WHERE href IS NOT NULL;
ALTER TABLE a_calendar_exceptions DROP COLUMN calendar_id;
ALTER TABLE a_calendar_events DROP COLUMN calendar_id;
DROP INDEX a_calendar_views_by_calendar;
DROP TABLE a_calendar_views;
DROP INDEX a_calendar_removed_by_seq;
DROP TABLE a_calendar_removed;
DROP INDEX a_calendar_calendars_by_owner;
DROP INDEX a_calendar_calendars_legacy;
DROP TABLE a_calendar_calendars;
