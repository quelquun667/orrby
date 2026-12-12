-- Several lists of reminders per account (1.9.0): the same model as the
-- Calendar's calendars (see its migration 00005), names prefixed
-- a_reminders_. A reminder's list_id names its list; owner_id stays the
-- list's owner. a_reminders_sync and a_reminders_gone are out of service:
-- emptied here, kept only because migrations only add.
--
-- +goose Up
CREATE TABLE a_reminders_lists (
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
CREATE UNIQUE INDEX a_reminders_lists_legacy ON a_reminders_lists (owner_id) WHERE legacy = 1;
CREATE INDEX a_reminders_lists_by_owner ON a_reminders_lists (owner_id, ordering, id);

INSERT INTO a_reminders_lists (id, owner_id, legacy, name, colour, dav_colour, ordering,
                               epoch, seq, floor, home_tz, created_at)
    SELECT 1 + (random() & 9007199254740991) % 9007199254740991, owner_id, 1, name, 'teal', colour, ordering,
           epoch, seq, floor, home_tz, CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    FROM a_reminders_sync;
INSERT INTO a_reminders_lists (id, owner_id, legacy, epoch, created_at)
    SELECT 1 + (random() & 9007199254740991) % 9007199254740991, owner_id, 1, lower(hex(randomblob(4))),
           CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    FROM (SELECT DISTINCT owner_id FROM a_reminders_reminders
          WHERE owner_id NOT IN (SELECT owner_id FROM a_reminders_sync));

ALTER TABLE a_reminders_reminders ADD COLUMN list_id INTEGER;
UPDATE a_reminders_reminders SET list_id =
    (SELECT l.id FROM a_reminders_lists l WHERE l.owner_id = a_reminders_reminders.owner_id AND l.legacy = 1);

CREATE TABLE a_reminders_removed (
    list_id INTEGER NOT NULL REFERENCES a_reminders_lists (id) ON DELETE CASCADE,
    href    TEXT    NOT NULL,
    seq     INTEGER NOT NULL,
    gone_at INTEGER NOT NULL,
    PRIMARY KEY (list_id, href)
) WITHOUT ROWID;
CREATE INDEX a_reminders_removed_by_seq ON a_reminders_removed (list_id, seq);
INSERT INTO a_reminders_removed (list_id, href, seq, gone_at)
    SELECT l.id, g.href, g.seq, g.gone_at
    FROM a_reminders_gone g JOIN a_reminders_lists l ON l.owner_id = g.owner_id AND l.legacy = 1;

CREATE TABLE a_reminders_views (
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    list_id    INTEGER NOT NULL REFERENCES a_reminders_lists (id) ON DELETE CASCADE,
    hidden     INTEGER NOT NULL DEFAULT 0 CHECK (hidden IN (0, 1)),
    colour     TEXT    NOT NULL DEFAULT '' CHECK (length(colour) <= 16),
    dav_colour TEXT    NOT NULL DEFAULT '' CHECK (dav_colour = '' OR length(dav_colour) = 9),
    ordering   INTEGER,
    PRIMARY KEY (user_id, list_id)
) WITHOUT ROWID;
CREATE INDEX a_reminders_views_by_list ON a_reminders_views (list_id);

CREATE INDEX a_reminders_by_list_due ON a_reminders_reminders (list_id, done_at, due_at, id);
CREATE INDEX a_reminders_by_list_revision ON a_reminders_reminders (list_id, revision);
CREATE UNIQUE INDEX a_reminders_by_list_href ON a_reminders_reminders (list_id, href) WHERE href IS NOT NULL;
CREATE UNIQUE INDEX a_reminders_by_list_uid ON a_reminders_reminders (list_id, uid) WHERE uid IS NOT NULL;
DROP INDEX a_reminders_by_href;
DROP INDEX a_reminders_by_uid;

-- +goose StatementBegin
CREATE TRIGGER a_reminders_list_bi BEFORE INSERT ON a_reminders_reminders
WHEN NEW.list_id IS NULL OR NOT EXISTS
    (SELECT 1 FROM a_reminders_lists l WHERE l.id = NEW.list_id AND l.owner_id = NEW.owner_id)
BEGIN
    SELECT RAISE(ABORT, 'reminders: a reminder belongs to a list of its owner');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER a_reminders_list_bu BEFORE UPDATE OF list_id, owner_id ON a_reminders_reminders
WHEN NEW.list_id IS NULL OR NOT EXISTS
    (SELECT 1 FROM a_reminders_lists l WHERE l.id = NEW.list_id AND l.owner_id = NEW.owner_id)
BEGIN
    SELECT RAISE(ABORT, 'reminders: a reminder belongs to a list of its owner');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER a_reminders_lists_owner_bu BEFORE UPDATE OF owner_id ON a_reminders_lists
WHEN NEW.owner_id IS NOT OLD.owner_id
BEGIN
    SELECT RAISE(ABORT, 'reminders: the owner of a list does not change');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER a_reminders_lists_ad AFTER DELETE ON a_reminders_lists
BEGIN
    DELETE FROM a_reminders_reminders WHERE list_id = OLD.id;
END;
-- +goose StatementEnd

DELETE FROM a_reminders_gone;
DELETE FROM a_reminders_sync;

-- +goose Down
-- Only for the tests: the reminders of the lists other than legacy are lost,
-- and an account whose legacy list was deleted loses all its reminders and
-- its sync state (a person goes back through the copy of the database made
-- before the migration, #29).
INSERT INTO a_reminders_sync (owner_id, epoch, seq, floor, home_tz, name, colour, ordering)
    SELECT owner_id, epoch, seq, floor, home_tz, name, dav_colour, ordering FROM a_reminders_lists WHERE legacy = 1;
INSERT INTO a_reminders_gone (owner_id, href, seq, gone_at)
    SELECT l.owner_id, r.href, r.seq, r.gone_at
    FROM a_reminders_removed r JOIN a_reminders_lists l ON l.id = r.list_id AND l.legacy = 1;
DROP TRIGGER a_reminders_lists_ad;
DROP TRIGGER a_reminders_lists_owner_bu;
DROP TRIGGER a_reminders_list_bu;
DROP TRIGGER a_reminders_list_bi;
DELETE FROM a_reminders_reminders WHERE list_id NOT IN (SELECT id FROM a_reminders_lists WHERE legacy = 1);
DROP INDEX a_reminders_by_list_uid;
DROP INDEX a_reminders_by_list_href;
DROP INDEX a_reminders_by_list_revision;
DROP INDEX a_reminders_by_list_due;
CREATE UNIQUE INDEX a_reminders_by_uid ON a_reminders_reminders (owner_id, uid) WHERE uid IS NOT NULL;
CREATE UNIQUE INDEX a_reminders_by_href ON a_reminders_reminders (owner_id, href) WHERE href IS NOT NULL;
ALTER TABLE a_reminders_reminders DROP COLUMN list_id;
DROP INDEX a_reminders_views_by_list;
DROP TABLE a_reminders_views;
DROP INDEX a_reminders_removed_by_seq;
DROP TABLE a_reminders_removed;
DROP INDEX a_reminders_lists_by_owner;
DROP INDEX a_reminders_lists_legacy;
DROP TABLE a_reminders_lists;
