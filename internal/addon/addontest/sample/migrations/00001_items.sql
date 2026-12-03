-- +goose Up
CREATE TABLE a_sample_items (
    id         INTEGER PRIMARY KEY,
    owner_id   INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title      TEXT    NOT NULL CHECK (title <> ''),
    created_at INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE INDEX a_sample_items_owner ON a_sample_items (owner_id);

CREATE VIRTUAL TABLE a_sample_fts USING fts5(
    title,
    content = 'a_sample_items',
    content_rowid = 'id',
    tokenize = 'trigram remove_diacritics 1'
);

-- +goose StatementBegin
CREATE TRIGGER a_sample_items_ai AFTER INSERT ON a_sample_items BEGIN
    INSERT INTO a_sample_fts (rowid, title) VALUES (new.id, new.title);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER a_sample_items_ad AFTER DELETE ON a_sample_items BEGIN
    INSERT INTO a_sample_fts (a_sample_fts, rowid, title) VALUES ('delete', old.id, old.title);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER a_sample_items_au AFTER UPDATE OF title ON a_sample_items BEGIN
    INSERT INTO a_sample_fts (a_sample_fts, rowid, title) VALUES ('delete', old.id, old.title);
    INSERT INTO a_sample_fts (rowid, title) VALUES (new.id, new.title);
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE a_sample_fts;
DROP TABLE a_sample_items;
