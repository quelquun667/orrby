-- Moving the managed storage to another one after setup (1.10.0): local to
-- S3, S3 to local, S3 to another S3. One move is open at a time, from its
-- start until its old storage is erased (or the move is cancelled, or a
-- restore forgets it). The source stays the storage in use until the
-- switch commits; the settings storage_backend and storage.s3.* and the
-- secrets s3.default.* change in that one transaction.
--
-- storage_move: one row per move, kept after it ends (the last one is
-- shown). source_json and target_json hold the S3 identity (endpoint,
-- region, bucket, prefix, path_style) or '{}' for local: never a key; the
-- target's keys are in the secrets store as s3.target.access_key and
-- s3.target.secret_key until the switch, the old storage's as
-- s3.old.access_key and s3.old.secret_key until it is erased.
--
-- storage_move_keys: every key copied and checked, with its size. The
-- catch-up copies what the database names and this table does not; after
-- the switch, the keys no row names any more are queued for delete on the
-- new storage; the erase of the old storage deletes these keys there, and
-- nothing else.
--
-- storage_move_problems: the objects missing or different at the source,
-- all of them (the screen shows the first 1000); problems_count is their
-- number, problems_accepted the number the administrator approved.
-- +goose Up
CREATE TABLE storage_move (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    state             TEXT    NOT NULL CHECK (state IN ('copying', 'paused', 'catching_up', 'freezing',
                          'awaiting_approval', 'failed', 'cancelling', 'cancelled', 'switched',
                          'old_deleting', 'old_deleted', 'old_forgotten')),
    source_kind       TEXT    NOT NULL CHECK (source_kind IN ('local', 's3')),
    source_json       TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(source_json)),
    target_kind       TEXT    NOT NULL CHECK (target_kind IN ('local', 's3')),
    target_json       TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(target_json)),
    started_by        INTEGER REFERENCES users (id) ON DELETE SET NULL,
    started_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL,
    switched_at       INTEGER,
    ended_at          INTEGER,
    total_objects     INTEGER NOT NULL DEFAULT 0 CHECK (total_objects >= 0),
    total_bytes       INTEGER NOT NULL DEFAULT 0 CHECK (total_bytes >= 0),
    done_objects      INTEGER NOT NULL DEFAULT 0 CHECK (done_objects >= 0),
    done_bytes        INTEGER NOT NULL DEFAULT 0 CHECK (done_bytes >= 0),
    passes            INTEGER NOT NULL DEFAULT 0 CHECK (passes >= 0),
    freeze_tries      INTEGER NOT NULL DEFAULT 0 CHECK (freeze_tries >= 0),
    reason            TEXT    NOT NULL DEFAULT '' CHECK (length(reason) <= 64),
    reason_key        TEXT    NOT NULL DEFAULT '' CHECK (length(reason_key) <= 43),
    problems_count    INTEGER NOT NULL DEFAULT 0 CHECK (problems_count >= 0),
    problems_accepted INTEGER NOT NULL DEFAULT 0 CHECK (problems_accepted >= 0),
    old_erased_keys   INTEGER NOT NULL DEFAULT 0 CHECK (old_erased_keys >= 0),
    reminded_at       INTEGER,
    fence_name        TEXT    NOT NULL DEFAULT '' CHECK (length(fence_name) <= 64)
);

CREATE TABLE storage_move_keys (
    move_id    INTEGER NOT NULL REFERENCES storage_move (id) ON DELETE CASCADE,
    object_key TEXT    NOT NULL CHECK (length(object_key) BETWEEN 36 AND 43),
    size       INTEGER NOT NULL CHECK (size >= 0),
    PRIMARY KEY (move_id, object_key)
) WITHOUT ROWID;

CREATE TABLE storage_move_problems (
    move_id    INTEGER NOT NULL REFERENCES storage_move (id) ON DELETE CASCADE,
    object_key TEXT    NOT NULL CHECK (length(object_key) BETWEEN 36 AND 43),
    kind       TEXT    NOT NULL CHECK (kind IN ('source_missing', 'source_mismatch')),
    found_at   INTEGER NOT NULL,
    PRIMARY KEY (move_id, object_key)
) WITHOUT ROWID;

-- +goose StatementBegin
CREATE TRIGGER storage_move_one_open BEFORE INSERT ON storage_move
WHEN EXISTS (SELECT 1 FROM storage_move
             WHERE state NOT IN ('cancelled', 'old_deleted', 'old_forgotten'))
BEGIN
    SELECT RAISE(ABORT, 'storage_move: another move is open');
END;
-- +goose StatementEnd

-- A closed move stays closed: an UPDATE cannot open a second move.
-- +goose StatementBegin
CREATE TRIGGER storage_move_closed_final BEFORE UPDATE OF state ON storage_move
WHEN OLD.state IN ('cancelled', 'old_deleted', 'old_forgotten') AND NEW.state IS NOT OLD.state
BEGIN
    SELECT RAISE(ABORT, 'storage_move: a closed move stays closed');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER storage_move_closed_final;
DROP TRIGGER storage_move_one_open;
DROP TABLE storage_move_problems;
DROP TABLE storage_move_keys;
DROP TABLE storage_move;
