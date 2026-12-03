-- The text search ranked the notes of every account and filtered by owner
-- afterwards, so a short query ("a*") cost the whole server on each key
-- press. The new index carries the owner as an indexed column, a word of
-- its own ("12"), which a query restricts to before the ranking, and
-- indexes the first one and two letters of every word (prefix = '1 2'),
-- which is what a one or two letter query reads.
--
-- Only additions: a new table, new triggers, and the notes that exist are
-- indexed in it. The previous index (a_notes_fts) stays, emptied: an Up
-- section does not drop a table. Its triggers go, since the new ones keep
-- the new index.
--
-- The old index (a_notes_fts) is out of service: emptied, with no trigger, and
-- kept only because migrations only add. Do not check it with
-- INSERT INTO a_notes_fts(a_notes_fts, rank) VALUES ('integrity-check', 1): that
-- check compares it with the content table and fails by construction.

-- +goose Up
CREATE VIRTUAL TABLE a_notes_search USING fts5(
    title,
    body,
    owner_id,
    content = 'a_notes_notes',
    content_rowid = 'id',
    prefix = '1 2',
    tokenize = 'unicode61 remove_diacritics 2'
);

INSERT INTO a_notes_search (rowid, title, body, owner_id)
    SELECT id, title, body, owner_id FROM a_notes_notes;

DROP TRIGGER a_notes_notes_ai;
DROP TRIGGER a_notes_notes_ad;
DROP TRIGGER a_notes_notes_au;
INSERT INTO a_notes_fts (a_notes_fts) VALUES ('delete-all');

-- +goose StatementBegin
CREATE TRIGGER a_notes_search_ai AFTER INSERT ON a_notes_notes BEGIN
    INSERT INTO a_notes_search (rowid, title, body, owner_id) VALUES (new.id, new.title, new.body, new.owner_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER a_notes_search_ad AFTER DELETE ON a_notes_notes BEGIN
    INSERT INTO a_notes_search (a_notes_search, rowid, title, body, owner_id) VALUES ('delete', old.id, old.title, old.body, old.owner_id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER a_notes_search_au AFTER UPDATE OF title, body, owner_id ON a_notes_notes BEGIN
    INSERT INTO a_notes_search (a_notes_search, rowid, title, body, owner_id) VALUES ('delete', old.id, old.title, old.body, old.owner_id);
    INSERT INTO a_notes_search (rowid, title, body, owner_id) VALUES (new.id, new.title, new.body, new.owner_id);
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER a_notes_search_ai;
DROP TRIGGER a_notes_search_ad;
DROP TRIGGER a_notes_search_au;
DROP TABLE a_notes_search;

-- +goose StatementBegin
CREATE TRIGGER a_notes_notes_ai AFTER INSERT ON a_notes_notes BEGIN
    INSERT INTO a_notes_fts (rowid, title, body) VALUES (new.id, new.title, new.body);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER a_notes_notes_ad AFTER DELETE ON a_notes_notes BEGIN
    INSERT INTO a_notes_fts (a_notes_fts, rowid, title, body) VALUES ('delete', old.id, old.title, old.body);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER a_notes_notes_au AFTER UPDATE OF title, body ON a_notes_notes BEGIN
    INSERT INTO a_notes_fts (a_notes_fts, rowid, title, body) VALUES ('delete', old.id, old.title, old.body);
    INSERT INTO a_notes_fts (rowid, title, body) VALUES (new.id, new.title, new.body);
END;
-- +goose StatementEnd

INSERT INTO a_notes_fts (a_notes_fts) VALUES ('rebuild');
