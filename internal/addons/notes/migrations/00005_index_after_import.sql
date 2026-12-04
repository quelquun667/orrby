-- An import of many notes no longer writes the text index (a_notes_search)
-- under the write lock of its transaction: the notes it writes are marked
-- in a_notes_index_queue, and the index is caught up after the commit, in
-- small batches of their own (indexer.go). Search finds the imported notes
-- a few moments after the import.
--
-- The rule the triggers keep, at every moment: a note that is not in
-- a_notes_index_queue is in the index with exactly its current title, body
-- and owner; a note that is in it is not in the index at all. An external
-- content index must only ever be told to 'delete' the values it indexed:
-- a queued note is never sent a 'delete'.
--
-- a_notes_index_defer holds one row while an import writes, inside its
-- transaction only (it is never committed): the triggers then queue the
-- notes instead of indexing them, and the values a note had in the index
-- before it changed or went are kept in a_notes_index_gone, sent to
-- 'delete' by the indexer later, before any queued note is indexed.
--
-- Only additions: three tables, and the three triggers of 00003 replaced by
-- new ones. A database of an earlier version has every note in the index
-- and an empty queue: it keeps its index as it is.

-- +goose Up
CREATE TABLE a_notes_index_queue (
    note_id INTEGER PRIMARY KEY
);

CREATE TABLE a_notes_index_gone (
    seq INTEGER PRIMARY KEY,
    note_id INTEGER NOT NULL,
    owner_id INTEGER NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    bytes INTEGER NOT NULL
);
CREATE INDEX a_notes_index_gone_by_note ON a_notes_index_gone (note_id);

CREATE TABLE a_notes_index_defer (
    one INTEGER PRIMARY KEY CHECK (one = 1)
);

DROP TRIGGER a_notes_search_ai;
DROP TRIGGER a_notes_search_ad;
DROP TRIGGER a_notes_search_au;

-- A new note: the values a former note of the same id left in the index go
-- first (the index would otherwise mix the two), then the note is queued
-- during an import, indexed otherwise.
-- +goose StatementBegin
CREATE TRIGGER a_notes_search_ai AFTER INSERT ON a_notes_notes BEGIN
    INSERT INTO a_notes_search (a_notes_search, rowid, title, body, owner_id)
        SELECT 'delete', note_id, title, body, owner_id FROM a_notes_index_gone WHERE note_id = new.id ORDER BY seq;
    DELETE FROM a_notes_index_gone WHERE note_id = new.id;
    INSERT OR IGNORE INTO a_notes_index_queue (note_id)
        SELECT new.id WHERE EXISTS (SELECT 1 FROM a_notes_index_defer);
    INSERT INTO a_notes_search (rowid, title, body, owner_id)
        SELECT new.id, new.title, new.body, new.owner_id
        WHERE NOT EXISTS (SELECT 1 FROM a_notes_index_queue WHERE note_id = new.id);
END;
-- +goose StatementEnd

-- A note that goes: a queued note was never indexed, it only leaves the
-- queue; an indexed one leaves the index, or during an import its indexed
-- values are kept for the indexer.
-- +goose StatementBegin
CREATE TRIGGER a_notes_search_ad AFTER DELETE ON a_notes_notes BEGIN
    INSERT INTO a_notes_index_gone (note_id, owner_id, title, body, bytes)
        SELECT old.id, old.owner_id, old.title, old.body, old.body_bytes
        WHERE EXISTS (SELECT 1 FROM a_notes_index_defer)
          AND NOT EXISTS (SELECT 1 FROM a_notes_index_queue WHERE note_id = old.id);
    INSERT INTO a_notes_search (a_notes_search, rowid, title, body, owner_id)
        SELECT 'delete', old.id, old.title, old.body, old.owner_id
        WHERE NOT EXISTS (SELECT 1 FROM a_notes_index_defer)
          AND NOT EXISTS (SELECT 1 FROM a_notes_index_queue WHERE note_id = old.id);
    DELETE FROM a_notes_index_queue WHERE note_id = old.id;
END;
-- +goose StatementEnd

-- A note that changes: a queued note stays queued (the indexer reads its
-- values when it comes); an indexed one is indexed again, or during an
-- import its indexed values are kept for the indexer and it is queued.
-- +goose StatementBegin
CREATE TRIGGER a_notes_search_au AFTER UPDATE OF title, body, owner_id ON a_notes_notes BEGIN
    INSERT INTO a_notes_index_gone (note_id, owner_id, title, body, bytes)
        SELECT old.id, old.owner_id, old.title, old.body, old.body_bytes
        WHERE EXISTS (SELECT 1 FROM a_notes_index_defer)
          AND NOT EXISTS (SELECT 1 FROM a_notes_index_queue WHERE note_id = old.id);
    INSERT OR IGNORE INTO a_notes_index_queue (note_id)
        SELECT new.id WHERE EXISTS (SELECT 1 FROM a_notes_index_defer);
    INSERT INTO a_notes_search (a_notes_search, rowid, title, body, owner_id)
        SELECT 'delete', old.id, old.title, old.body, old.owner_id
        WHERE NOT EXISTS (SELECT 1 FROM a_notes_index_queue WHERE note_id = old.id);
    INSERT INTO a_notes_search (rowid, title, body, owner_id)
        SELECT new.id, new.title, new.body, new.owner_id
        WHERE NOT EXISTS (SELECT 1 FROM a_notes_index_queue WHERE note_id = new.id);
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER a_notes_search_ai;
DROP TRIGGER a_notes_search_ad;
DROP TRIGGER a_notes_search_au;
DROP TABLE a_notes_index_defer;
DROP TABLE a_notes_index_gone;
DROP TABLE a_notes_index_queue;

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

-- The queued notes and the values kept for the indexer are lost with their
-- tables: the index is made again from the notes.
INSERT INTO a_notes_search (a_notes_search) VALUES ('rebuild');
