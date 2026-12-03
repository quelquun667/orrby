-- Account and space ids are never given out twice (issue #75). users and
-- spaces were "INTEGER PRIMARY KEY": SQLite hands out the highest id plus
-- one, so deleting the newest account or space and creating another gave the
-- new one the old id, and a link, an upload, a cache, a log line or a
-- thumbnail made for the old one could reach the new one. AUTOINCREMENT
-- keeps the highest id ever given in sqlite_sequence and never goes below it.
--
-- SQLite cannot add AUTOINCREMENT to a table: both tables are rebuilt (new
-- table, copy, drop, rename), the one exception to "migrations only add"
-- (decision of 16/11/2026, before v0.1.0; see destructiveAllowed in
-- migrate_test.go). Columns, values, constraints, indexes and triggers stay
-- as they were. The ids of the rows are kept, so every reference stays.
--
-- Only the ids handed out from now on are protected: before this migration
-- SQLite kept no trace of an id given to a row deleted since, so when the
-- newest account (or space) was deleted before it, its id can still be given
-- once more. Any other deleted id is below the highest one and stays unused.
--
-- Foreign keys must be off while users and spaces are dropped (dropping a
-- table runs an implicit DELETE, which would cascade to sessions, nodes...),
-- and PRAGMA foreign_keys does nothing inside a transaction: so goose runs
-- this file outside its own transaction, and the file opens its own. A crash
-- before COMMIT leaves the old schema; one between COMMIT and goose's version
-- row runs the file again on rebuilt tables, which keeps their counter.

-- +goose NO TRANSACTION

-- +goose Up
PRAGMA foreign_keys = OFF;
BEGIN IMMEDIATE;

-- Foreign key problems already there before the rebuild: the rebuild must
-- add none (an existing one is not this migration's to fix).
CREATE TEMP TABLE id_rebuild_fk_before AS SELECT * FROM pragma_foreign_key_check;

-- It refers to spaces, which is dropped below: ALTER TABLE ... RENAME refuses
-- to run while a trigger names a table that does not exist.
DROP TRIGGER preview_jobs_set_owner;

CREATE TABLE users_new (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    username      TEXT    NOT NULL COLLATE NOCASE UNIQUE CHECK (username <> ''),
    password_hash TEXT,
    is_admin      BOOLEAN NOT NULL DEFAULT 0 CHECK (is_admin IN (0, 1)),
    disabled      BOOLEAN NOT NULL DEFAULT 0 CHECK (disabled IN (0, 1)),
    source        TEXT    NOT NULL DEFAULT 'local' CHECK (source IN ('local', 'ldap', 'oidc')),
    external_id   TEXT,
    quota_bytes   INTEGER CHECK (quota_bytes IS NULL OR quota_bytes >= 0),
    created_at    INTEGER NOT NULL DEFAULT (unixepoch()),
    last_login_at INTEGER,
    CHECK ((source = 'local' AND external_id IS NULL)
        OR (source <> 'local' AND external_id IS NOT NULL AND password_hash IS NULL)),
    UNIQUE (source, external_id)
);
INSERT INTO users_new (id, username, password_hash, is_admin, disabled, source,
                       external_id, quota_bytes, created_at, last_login_at)
SELECT id, username, password_hash, is_admin, disabled, source,
       external_id, quota_bytes, created_at, last_login_at
FROM users ORDER BY id;
-- The counter: the highest id, or the counter of a run of this file that
-- committed without goose recording it, whichever is higher. Belt and
-- braces: SQLite already raises the counter to the highest id copied, and
-- DROP TABLE already deletes the old table's counter (the DELETE below);
-- both are kept so the counter does not rest on those two behaviours.
INSERT INTO sqlite_sequence (name, seq)
SELECT 'users_new', 0 WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'users_new');
UPDATE sqlite_sequence SET seq = max(seq,
        coalesce((SELECT max(id) FROM users), 0),
        coalesce((SELECT max(seq) FROM sqlite_sequence WHERE name = 'users'), 0))
WHERE name = 'users_new';
DROP TABLE users;
DELETE FROM sqlite_sequence WHERE name = 'users';
ALTER TABLE users_new RENAME TO users;

-- +goose StatementBegin
CREATE TRIGGER users_delete_acl AFTER DELETE ON users
BEGIN
    DELETE FROM acl_entries WHERE principal_type = 'user' AND principal_id = OLD.id;
END;
-- +goose StatementEnd

CREATE TABLE spaces_new (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT    NOT NULL CHECK (name <> ''),
    type       TEXT    NOT NULL CHECK (type IN ('managed', 'mounted')),
    owner_id   INTEGER UNIQUE REFERENCES users (id) ON DELETE RESTRICT,
    root_path  TEXT,
    read_only  BOOLEAN NOT NULL DEFAULT 0 CHECK (read_only IN (0, 1)),
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    CHECK ((type = 'managed' AND root_path IS NULL AND read_only = 0)
        OR (type = 'mounted' AND root_path IS NOT NULL AND root_path <> '' AND owner_id IS NULL))
);
INSERT INTO spaces_new (id, name, type, owner_id, root_path, read_only, created_at)
SELECT id, name, type, owner_id, root_path, read_only, created_at
FROM spaces ORDER BY id;
INSERT INTO sqlite_sequence (name, seq)
SELECT 'spaces_new', 0 WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'spaces_new');
UPDATE sqlite_sequence SET seq = max(seq,
        coalesce((SELECT max(id) FROM spaces), 0),
        coalesce((SELECT max(seq) FROM sqlite_sequence WHERE name = 'spaces'), 0))
WHERE name = 'spaces_new';
DROP TABLE spaces;
DELETE FROM sqlite_sequence WHERE name = 'spaces';
ALTER TABLE spaces_new RENAME TO spaces;

-- +goose StatementBegin
CREATE TRIGGER preview_jobs_set_owner AFTER INSERT ON preview_jobs
BEGIN
    UPDATE preview_jobs SET owner = COALESCE((
        SELECT CASE WHEN s.owner_id IS NOT NULL THEN 'u' || s.owner_id ELSE 's' || s.id END
        FROM nodes n JOIN spaces s ON s.id = n.space_id WHERE n.id = NEW.node_id
    ), '')
    WHERE id = NEW.id;
END;
-- +goose StatementEnd

-- A failed check aborts the statement, and the migration with it: goose
-- reports the error, Migrate closes the connection, the transaction rolls
-- back. The integrity check reads only the two rebuilt tables and their
-- indexes: a defect already elsewhere is not this migration's to fix, and
-- would otherwise stop every start (it is in the copy too). It also keeps
-- the write lock from being held while every node is read again.
CREATE TEMP TABLE id_rebuild_check (
    fk_ok        INTEGER CONSTRAINT foreign_key_check_adds_nothing CHECK (fk_ok = 1),
    integrity_ok INTEGER CONSTRAINT integrity_check_is_ok CHECK (integrity_ok = 1)
);
INSERT INTO id_rebuild_check (fk_ok, integrity_ok) VALUES (
    NOT EXISTS (SELECT * FROM pragma_foreign_key_check EXCEPT SELECT * FROM id_rebuild_fk_before),
    (SELECT group_concat(integrity_check, '; ') FROM pragma_integrity_check('users')) = 'ok'
    AND (SELECT group_concat(integrity_check, '; ') FROM pragma_integrity_check('spaces')) = 'ok');
DROP TABLE id_rebuild_check;
DROP TABLE id_rebuild_fk_before;

COMMIT;
PRAGMA foreign_keys = ON;

-- +goose Down
-- Back to the tables of schema 12, same procedure: ids are kept, the
-- counters go (SQLite deletes them with the tables).
PRAGMA foreign_keys = OFF;
BEGIN IMMEDIATE;

CREATE TEMP TABLE id_rebuild_fk_before AS SELECT * FROM pragma_foreign_key_check;

DROP TRIGGER preview_jobs_set_owner;

CREATE TABLE users_old (
    id            INTEGER PRIMARY KEY,
    username      TEXT    NOT NULL COLLATE NOCASE UNIQUE CHECK (username <> ''),
    password_hash TEXT,
    is_admin      BOOLEAN NOT NULL DEFAULT 0 CHECK (is_admin IN (0, 1)),
    disabled      BOOLEAN NOT NULL DEFAULT 0 CHECK (disabled IN (0, 1)),
    source        TEXT    NOT NULL DEFAULT 'local' CHECK (source IN ('local', 'ldap', 'oidc')),
    external_id   TEXT,
    quota_bytes   INTEGER CHECK (quota_bytes IS NULL OR quota_bytes >= 0),
    created_at    INTEGER NOT NULL DEFAULT (unixepoch()),
    last_login_at INTEGER,
    CHECK ((source = 'local' AND external_id IS NULL)
        OR (source <> 'local' AND external_id IS NOT NULL AND password_hash IS NULL)),
    UNIQUE (source, external_id)
);
INSERT INTO users_old (id, username, password_hash, is_admin, disabled, source,
                       external_id, quota_bytes, created_at, last_login_at)
SELECT id, username, password_hash, is_admin, disabled, source,
       external_id, quota_bytes, created_at, last_login_at
FROM users ORDER BY id;
DROP TABLE users;
ALTER TABLE users_old RENAME TO users;

-- +goose StatementBegin
CREATE TRIGGER users_delete_acl AFTER DELETE ON users
BEGIN
    DELETE FROM acl_entries WHERE principal_type = 'user' AND principal_id = OLD.id;
END;
-- +goose StatementEnd

CREATE TABLE spaces_old (
    id         INTEGER PRIMARY KEY,
    name       TEXT    NOT NULL CHECK (name <> ''),
    type       TEXT    NOT NULL CHECK (type IN ('managed', 'mounted')),
    owner_id   INTEGER UNIQUE REFERENCES users (id) ON DELETE RESTRICT,
    root_path  TEXT,
    read_only  BOOLEAN NOT NULL DEFAULT 0 CHECK (read_only IN (0, 1)),
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    CHECK ((type = 'managed' AND root_path IS NULL AND read_only = 0)
        OR (type = 'mounted' AND root_path IS NOT NULL AND root_path <> '' AND owner_id IS NULL))
);
INSERT INTO spaces_old (id, name, type, owner_id, root_path, read_only, created_at)
SELECT id, name, type, owner_id, root_path, read_only, created_at
FROM spaces ORDER BY id;
DROP TABLE spaces;
ALTER TABLE spaces_old RENAME TO spaces;

-- +goose StatementBegin
CREATE TRIGGER preview_jobs_set_owner AFTER INSERT ON preview_jobs
BEGIN
    UPDATE preview_jobs SET owner = COALESCE((
        SELECT CASE WHEN s.owner_id IS NOT NULL THEN 'u' || s.owner_id ELSE 's' || s.id END
        FROM nodes n JOIN spaces s ON s.id = n.space_id WHERE n.id = NEW.node_id
    ), '')
    WHERE id = NEW.id;
END;
-- +goose StatementEnd

CREATE TEMP TABLE id_rebuild_check (
    fk_ok        INTEGER CONSTRAINT foreign_key_check_adds_nothing CHECK (fk_ok = 1),
    integrity_ok INTEGER CONSTRAINT integrity_check_is_ok CHECK (integrity_ok = 1)
);
INSERT INTO id_rebuild_check (fk_ok, integrity_ok) VALUES (
    NOT EXISTS (SELECT * FROM pragma_foreign_key_check EXCEPT SELECT * FROM id_rebuild_fk_before),
    (SELECT group_concat(integrity_check, '; ') FROM pragma_integrity_check('users')) = 'ok'
    AND (SELECT group_concat(integrity_check, '; ') FROM pragma_integrity_check('spaces')) = 'ok');
DROP TABLE id_rebuild_check;
DROP TABLE id_rebuild_fk_before;

COMMIT;
PRAGMA foreign_keys = ON;
