-- The text search ranked the reminders of every account and filtered by
-- owner afterwards, so a short query ("a*") cost the whole server on each
-- key press. The new index carries the owner as an indexed column, a word
-- of its own ("12"), which a query restricts to before the ranking, and
-- indexes the first one and two letters of every word (prefix = '1 2'),
-- which is what a one or two letter query reads.
--
-- Only additions: a new table, new triggers, and the reminders that exist
-- are indexed in it. The previous index (a_reminders_fts) stays, emptied:
-- an Up section does not drop a table. Its triggers go, since the new ones
-- keep the new index.
--
-- The old index (a_reminders_fts) is out of service: emptied, with no trigger, and
-- kept only because migrations only add. Do not check it with
-- INSERT INTO a_reminders_fts(a_reminders_fts, rank) VALUES ('integrity-check', 1): that
-- check compares it with the content table and fails by construction.

-- +goose Up
CREATE VIRTUAL TABLE a_reminders_search USING fts5(
    title,
    note,
    owner_id,
    content = 'a_reminders_reminders',
    content_rowid = 'id',
    prefix = '1 2',
    tokenize = 'unicode61 remove_diacritics 2'
);

INSERT INTO a_reminders_search (rowid, title, note, owner_id)
    SELECT id, title, note, owner_id FROM a_reminders_reminders;

DROP TRIGGER a_reminders_ai;
DROP TRIGGER a_reminders_ad;
DROP TRIGGER a_reminders_au;
INSERT INTO a_reminders_fts (a_reminders_fts) VALUES ('delete-all');

-- +goose StatementBegin
CREATE TRIGGER a_reminders_search_ai AFTER INSERT ON a_reminders_reminders BEGIN
    INSERT INTO a_reminders_search (rowid, title, note, owner_id) VALUES (new.id, new.title, new.note, new.owner_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER a_reminders_search_ad AFTER DELETE ON a_reminders_reminders BEGIN
    INSERT INTO a_reminders_search (a_reminders_search, rowid, title, note, owner_id) VALUES ('delete', old.id, old.title, old.note, old.owner_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER a_reminders_search_au AFTER UPDATE OF title, note, owner_id ON a_reminders_reminders BEGIN
    INSERT INTO a_reminders_search (a_reminders_search, rowid, title, note, owner_id) VALUES ('delete', old.id, old.title, old.note, old.owner_id);
    INSERT INTO a_reminders_search (rowid, title, note, owner_id) VALUES (new.id, new.title, new.note, new.owner_id);
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER a_reminders_search_ai;
DROP TRIGGER a_reminders_search_ad;
DROP TRIGGER a_reminders_search_au;
DROP TABLE a_reminders_search;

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

INSERT INTO a_reminders_fts (a_reminders_fts) VALUES ('rebuild');
