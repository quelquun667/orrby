-- +goose Up
-- An event is private to its owner. Its id is drawn at random (1 to
-- 2^53 - 1), so it is not reused once deleted: links to files (node_links)
-- name it. Times are Unix milliseconds.
--
-- Its start and end are kept as the person wrote them, on their wall clock
-- (start_local and end_local, "2026-03-30T09:00", and tz, the IANA zone of
-- their browser when they set it), and as the moments of the first
-- occurrence (start_at, end_at), worked out by the code from the three:
-- "every Thursday at 9:00" stays at 9:00 across a change of the clocks. An
-- event over whole days (all_day) keeps its first and last days at 00:00;
-- its moments run from the first midnight to the midnight after the last
-- day. anchor_day and anchor_month are the day and month a repeating series
-- started on (internal/addon/recur). text_bytes is the size of the title,
-- the place and the description in bytes of UTF-8, kept by the code, so
-- that the per-account ceiling is a sum over an index.
CREATE TABLE a_calendar_events (
    id           INTEGER PRIMARY KEY,
    owner_id     INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title        TEXT    NOT NULL CHECK (title <> '' AND length(title) <= 300),
    title_key    TEXT    NOT NULL,
    place        TEXT    NOT NULL DEFAULT '' CHECK (length(place) <= 300),
    description  TEXT    NOT NULL DEFAULT '' CHECK (length(CAST(description AS BLOB)) <= 10000),
    colour       TEXT    NOT NULL DEFAULT 'teal' CHECK (length(colour) <= 16),
    text_bytes   INTEGER NOT NULL DEFAULT 0,
    all_day      INTEGER NOT NULL DEFAULT 0 CHECK (all_day IN (0, 1)),
    start_local  TEXT    NOT NULL,
    end_local    TEXT    NOT NULL,
    tz           TEXT    NOT NULL CHECK (length(tz) <= 64),
    start_at     INTEGER NOT NULL,
    end_at       INTEGER NOT NULL,
    repeat       TEXT    NOT NULL DEFAULT 'none'
                         CHECK (repeat IN ('none', 'daily', 'weekly', 'monthly', 'yearly')),
    anchor_day   INTEGER NOT NULL DEFAULT 0,
    anchor_month INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    CHECK (end_at >= start_at)
);
CREATE INDEX a_calendar_by_start ON a_calendar_events (owner_id, repeat, start_at, id);
CREATE INDEX a_calendar_by_bytes ON a_calendar_events (owner_id, text_bytes);

-- One occurrence of a repeating event changed or deleted on its own ("this
-- one"). occurrence is the start of that occurrence on the wall clock, as
-- the series makes it ("2026-10-29T09:00"): a key that does not move when
-- the clocks change. A deleted occurrence is cancelled, with no moments; a
-- changed one holds all its fields, its own moments included, so that it
-- shows where it was moved to.
CREATE TABLE a_calendar_exceptions (
    event_id    INTEGER NOT NULL REFERENCES a_calendar_events (id) ON DELETE CASCADE,
    owner_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    occurrence  TEXT    NOT NULL,
    cancelled   INTEGER NOT NULL DEFAULT 0 CHECK (cancelled IN (0, 1)),
    title       TEXT    NOT NULL DEFAULT '' CHECK (length(title) <= 300),
    place       TEXT    NOT NULL DEFAULT '' CHECK (length(place) <= 300),
    description TEXT    NOT NULL DEFAULT '' CHECK (length(CAST(description AS BLOB)) <= 10000),
    colour      TEXT    NOT NULL DEFAULT 'teal' CHECK (length(colour) <= 16),
    text_bytes  INTEGER NOT NULL DEFAULT 0,
    all_day     INTEGER NOT NULL DEFAULT 0 CHECK (all_day IN (0, 1)),
    start_local TEXT    NOT NULL DEFAULT '',
    end_local   TEXT    NOT NULL DEFAULT '',
    tz          TEXT    NOT NULL DEFAULT '' CHECK (length(tz) <= 64),
    start_at    INTEGER,
    end_at      INTEGER,
    updated_at  INTEGER NOT NULL,
    PRIMARY KEY (event_id, occurrence),
    CHECK ((cancelled = 1) = (start_at IS NULL))
);
CREATE INDEX a_calendar_exceptions_by_start ON a_calendar_exceptions (owner_id, start_at);
CREATE INDEX a_calendar_exceptions_by_bytes ON a_calendar_exceptions (owner_id, text_bytes);

-- The text search index (external content: the text lives once, in
-- a_calendar_events). The owner is an indexed column, a word of its own,
-- which a query restricts to before the ranking (as Reminders and Notes
-- do); words, accents and case ignored, and the first one and two letters
-- of every word indexed for short queries.
CREATE VIRTUAL TABLE a_calendar_search USING fts5(
    title,
    place,
    description,
    owner_id,
    content = 'a_calendar_events',
    content_rowid = 'id',
    prefix = '1 2',
    tokenize = 'unicode61 remove_diacritics 2'
);

-- +goose StatementBegin
CREATE TRIGGER a_calendar_search_ai AFTER INSERT ON a_calendar_events BEGIN
    INSERT INTO a_calendar_search (rowid, title, place, description, owner_id)
        VALUES (new.id, new.title, new.place, new.description, new.owner_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER a_calendar_search_ad AFTER DELETE ON a_calendar_events BEGIN
    INSERT INTO a_calendar_search (a_calendar_search, rowid, title, place, description, owner_id)
        VALUES ('delete', old.id, old.title, old.place, old.description, old.owner_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER a_calendar_search_au AFTER UPDATE OF title, place, description, owner_id ON a_calendar_events BEGIN
    INSERT INTO a_calendar_search (a_calendar_search, rowid, title, place, description, owner_id)
        VALUES ('delete', old.id, old.title, old.place, old.description, old.owner_id);
    INSERT INTO a_calendar_search (rowid, title, place, description, owner_id)
        VALUES (new.id, new.title, new.place, new.description, new.owner_id);
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE a_calendar_search;
DROP TABLE a_calendar_exceptions;
DROP TABLE a_calendar_events;
