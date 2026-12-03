-- +goose Up
-- A reminder is private to its owner. Its id is drawn at random (1 to
-- 2^53 - 1), so it is not reused once deleted: links to files (node_links)
-- name it. Times are Unix milliseconds.
--
-- The due date is kept as the person wrote it, on their wall clock
-- (due_local, "2026-03-30T09:00", and tz, the IANA zone of their browser
-- when they set it), and as the moment it falls on (due_at), worked out by
-- the code from the two: "every day at 9:00" stays at 9:00 across a change
-- of the clocks, and the lists sort and filter on due_at. anchor_day and
-- anchor_month are the day and month a repeating series started on, so a
-- monthly reminder of the 31st falls on the 30th in April and on the 31st
-- again in May. text_bytes is the size of the title and the note in bytes
-- of UTF-8, kept by the code, so that the per-account ceiling is a sum over
-- an index.
CREATE TABLE a_reminders_reminders (
    id           INTEGER PRIMARY KEY,
    owner_id     INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title        TEXT    NOT NULL CHECK (title <> '' AND length(title) <= 300),
    title_key    TEXT    NOT NULL,
    note         TEXT    NOT NULL DEFAULT '' CHECK (length(CAST(note AS BLOB)) <= 10000),
    text_bytes   INTEGER NOT NULL DEFAULT 0,
    due_local    TEXT,
    tz           TEXT    NOT NULL DEFAULT '' CHECK (length(tz) <= 64),
    due_at       INTEGER,
    repeat       TEXT    NOT NULL DEFAULT 'none'
                         CHECK (repeat IN ('none', 'daily', 'weekly', 'monthly', 'yearly')),
    anchor_day   INTEGER NOT NULL DEFAULT 0,
    anchor_month INTEGER NOT NULL DEFAULT 0,
    done_at      INTEGER,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    CHECK ((due_local IS NULL) = (due_at IS NULL)),
    CHECK (due_at IS NOT NULL OR repeat = 'none')
);
CREATE INDEX a_reminders_by_due ON a_reminders_reminders (owner_id, done_at, due_at, id);
CREATE INDEX a_reminders_by_created ON a_reminders_reminders (owner_id, created_at, id);
CREATE INDEX a_reminders_by_title ON a_reminders_reminders (owner_id, title_key, id);
CREATE INDEX a_reminders_by_bytes ON a_reminders_reminders (owner_id, text_bytes);

-- The text search index (external content: the text lives once, in
-- a_reminders_reminders). Words; accents and case ignored.
CREATE VIRTUAL TABLE a_reminders_fts USING fts5(
    title,
    note,
    content = 'a_reminders_reminders',
    content_rowid = 'id',
    tokenize = 'unicode61 remove_diacritics 2'
);

-- +goose StatementBegin
CREATE TRIGGER a_reminders_ai AFTER INSERT ON a_reminders_reminders BEGIN
    INSERT INTO a_reminders_fts (rowid, title, note) VALUES (new.id, new.title, new.note);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER a_reminders_ad AFTER DELETE ON a_reminders_reminders BEGIN
    INSERT INTO a_reminders_fts (a_reminders_fts, rowid, title, note) VALUES ('delete', old.id, old.title, old.note);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER a_reminders_au AFTER UPDATE OF title, note ON a_reminders_reminders BEGIN
    INSERT INTO a_reminders_fts (a_reminders_fts, rowid, title, note) VALUES ('delete', old.id, old.title, old.note);
    INSERT INTO a_reminders_fts (rowid, title, note) VALUES (new.id, new.title, new.note);
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE a_reminders_fts;
DROP TABLE a_reminders_reminders;
