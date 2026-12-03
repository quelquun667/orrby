-- +goose Up
-- Notebooks and tags are private to their owner, as the notes are. name_key
-- is the lowercased name, so "Travail" and "travail" are one name.
CREATE TABLE a_notes_notebooks (
    id         INTEGER PRIMARY KEY,
    owner_id   INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name       TEXT    NOT NULL CHECK (name <> '' AND length(name) <= 100),
    name_key   TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE (owner_id, name_key)
);

CREATE TABLE a_notes_tags (
    id         INTEGER PRIMARY KEY,
    owner_id   INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name       TEXT    NOT NULL CHECK (name <> '' AND length(name) <= 50),
    name_key   TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE (owner_id, name_key)
);

-- A note's id is drawn at random (1 to 2^53 - 1), so it is not reused once
-- deleted: links to files (node_links) name it, and an account deleted with
-- its notes leaves its links behind. Times are Unix milliseconds. The body
-- is Markdown, at most 1 MiB of UTF-8.
CREATE TABLE a_notes_notes (
    id          INTEGER PRIMARY KEY,
    owner_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    notebook_id INTEGER REFERENCES a_notes_notebooks (id) ON DELETE SET NULL,
    title       TEXT    NOT NULL DEFAULT '' CHECK (length(title) <= 300),
    title_key   TEXT    NOT NULL DEFAULT '',
    body        TEXT    NOT NULL DEFAULT '' CHECK (length(CAST(body AS BLOB)) <= 1048576),
    pinned      INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1)),
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);
CREATE INDEX a_notes_notes_by_updated ON a_notes_notes (owner_id, pinned, updated_at, id);
CREATE INDEX a_notes_notes_by_created ON a_notes_notes (owner_id, pinned, created_at, id);
CREATE INDEX a_notes_notes_by_title ON a_notes_notes (owner_id, pinned, title_key, id);
CREATE INDEX a_notes_notes_notebook ON a_notes_notes (notebook_id);

CREATE TABLE a_notes_note_tags (
    note_id INTEGER NOT NULL REFERENCES a_notes_notes (id) ON DELETE CASCADE,
    tag_id  INTEGER NOT NULL REFERENCES a_notes_tags (id) ON DELETE CASCADE,
    PRIMARY KEY (note_id, tag_id)
);
CREATE INDEX a_notes_note_tags_tag ON a_notes_note_tags (tag_id, note_id);

-- The text search index (external content: the text lives once, in
-- a_notes_notes). Words; accents and case ignored.
CREATE VIRTUAL TABLE a_notes_fts USING fts5(
    title,
    body,
    content = 'a_notes_notes',
    content_rowid = 'id',
    tokenize = 'unicode61 remove_diacritics 2'
);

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

-- +goose Down
DROP TABLE a_notes_fts;
DROP TABLE a_notes_note_tags;
DROP TABLE a_notes_notes;
DROP TABLE a_notes_tags;
DROP TABLE a_notes_notebooks;
