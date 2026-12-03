-- Name index (v0.2): full-text search on the names of files and folders.
-- trigram finds any 3 characters in a name, case and accents folded
-- ("ecole" finds "École"). It needs SQLite 3.45 or later (the modernc
-- build has 3.54.1; TestTrigramRemoveDiacriticsAccepted checks it).
-- Trashed nodes stay in it: the search reads deleted_at from nodes.
--
-- The index keeps its own content (no content_rowid on nodes): nodes.id is
-- TEXT, so the hidden rowid of nodes is not stable, and VACUUM (or the
-- VACUUM INTO copies taken before a migration) may renumber it. Each row
-- carries the node's id instead (node_id UNINDEXED). FTS5 keeps its own
-- rowids as an INTEGER PRIMARY KEY of its _content table: VACUUM keeps them.
--
-- nodes_name_fts_rows gives the index row of each node, so the rename and
-- delete triggers reach that row by its rowid instead of reading the whole
-- index for an UNINDEXED column. The insert trigger takes the rowid FTS5
-- gave from last_insert_rowid(), which an INSERT into a virtual table sets,
-- also inside a trigger. A rowid freed by a delete may be given again: the
-- same trigger then writes its new row here.
--
-- Cost (issue #112): every insert tokenizes its name. columnsize = 0 spares
-- one table write per row; the length of a name, which bm25 reads, is then
-- counted again when asked. Measures in docs/upgrade.md.
--
-- The migration fills both from the existing nodes, which takes a few
-- seconds on a large index (docs/upgrade.md). Only an addition.

-- +goose Up
CREATE TABLE nodes_name_fts_rows (
    node_id   TEXT    PRIMARY KEY,
    fts_rowid INTEGER NOT NULL
) WITHOUT ROWID;

CREATE VIRTUAL TABLE nodes_name_fts USING fts5 (
    name,
    node_id UNINDEXED,
    tokenize = 'trigram remove_diacritics 1',
    columnsize = 0
);

INSERT INTO nodes_name_fts (name, node_id) SELECT name, id FROM nodes ORDER BY id;
INSERT INTO nodes_name_fts_rows (node_id, fts_rowid) SELECT node_id, rowid FROM nodes_name_fts;

-- +goose StatementBegin
CREATE TRIGGER nodes_name_fts_insert AFTER INSERT ON nodes
BEGIN
    INSERT INTO nodes_name_fts (name, node_id) VALUES (NEW.name, NEW.id);
    INSERT INTO nodes_name_fts_rows (node_id, fts_rowid) VALUES (NEW.id, last_insert_rowid());
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER nodes_name_fts_rename AFTER UPDATE OF name ON nodes
WHEN NEW.name IS NOT OLD.name
BEGIN
    UPDATE nodes_name_fts SET name = NEW.name
    WHERE rowid = (SELECT fts_rowid FROM nodes_name_fts_rows WHERE node_id = NEW.id);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER nodes_name_fts_delete AFTER DELETE ON nodes
BEGIN
    DELETE FROM nodes_name_fts
    WHERE rowid = (SELECT fts_rowid FROM nodes_name_fts_rows WHERE node_id = OLD.id);
    DELETE FROM nodes_name_fts_rows WHERE node_id = OLD.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER nodes_name_fts_delete;
DROP TRIGGER nodes_name_fts_rename;
DROP TRIGGER nodes_name_fts_insert;
DROP TABLE nodes_name_fts;
DROP TABLE nodes_name_fts_rows;
