-- The encryption of the files in an S3 bucket (1.12.0). One row, id 1:
-- the state of the files of the managed storage, the key in use (its id;
-- the key itself is in the secrets store, files.key.<id>), the pass that
-- encrypts or decrypts the files already there, and its progress.
--
-- state: off (nothing encrypted; key_id may name a key made for an
-- activation not started yet), encrypting (new writes are encrypted, the
-- pass encrypts the rest), on (every object is encrypted), decrypting (new
-- writes are in the clear, the pass decrypts the rest). paused: an
-- encrypting or decrypting pass stopped, with its reason. Only additions.
--
-- files_crypt_keys: the keys a pass has handled (rewritten, or found
-- already in the target form), WITHOUT ROWID like storage_move_keys.
-- files_crypt_problems: the keys a pass could not handle, with the kind.
-- Both are emptied when a new pass starts (pass_id).
-- files_crypt_inflight: the objects a pass is promoting, each with the
-- version the promotion replaces and the temporary's version, written
-- before the promotion; Boot finishes them after a crash (two objects are
-- rewritten at a time: no single current key).

-- +goose Up
CREATE TABLE files_crypt (
    id                 INTEGER PRIMARY KEY CHECK (id = 1),
    state              TEXT    NOT NULL DEFAULT 'off'
                       CHECK (state IN ('off', 'encrypting', 'on', 'decrypting')),
    paused             INTEGER NOT NULL DEFAULT 0 CHECK (paused IN (0, 1)),
    pause_reason       TEXT    NOT NULL DEFAULT ''
                       CHECK (pause_reason IN ('', 'admin', 'service_down', 'key_locked', 'problems')),
    key_id             TEXT    NOT NULL DEFAULT '' CHECK (key_id = '' OR length(key_id) = 16),
    recovery_shown_at  INTEGER,            -- Unix seconds: the recovery key given out last; NULL never
    pass_id            INTEGER NOT NULL DEFAULT 0 CHECK (pass_id >= 0),
    started_at         INTEGER,            -- Unix seconds, the pass's start
    finished_at        INTEGER,            -- Unix seconds, the last pass's end
    updated_at         INTEGER NOT NULL DEFAULT 0,
    objects_total      INTEGER NOT NULL DEFAULT 0 CHECK (objects_total >= 0),
    bytes_total        INTEGER NOT NULL DEFAULT 0 CHECK (bytes_total >= 0),
    objects_done       INTEGER NOT NULL DEFAULT 0 CHECK (objects_done >= 0),
    bytes_done         INTEGER NOT NULL DEFAULT 0 CHECK (bytes_done >= 0),
    problems_count     INTEGER NOT NULL DEFAULT 0 CHECK (problems_count >= 0),
    versions_removed   INTEGER NOT NULL DEFAULT 0 CHECK (versions_removed >= 0),
    versions_kept      INTEGER NOT NULL DEFAULT 0 CHECK (versions_kept >= 0),
    CHECK (state = 'off' OR key_id <> ''),
    CHECK (paused = 0 OR state IN ('encrypting', 'decrypting')),
    CHECK ((paused = 0) = (pause_reason = ''))
);
INSERT INTO files_crypt (id) VALUES (1);

CREATE TABLE files_crypt_keys (
    pass_id    INTEGER NOT NULL,
    object_key TEXT    NOT NULL,
    size       INTEGER NOT NULL, -- the size in the clear; -1 unknown
    PRIMARY KEY (pass_id, object_key)
) WITHOUT ROWID;

CREATE TABLE files_crypt_problems (
    pass_id    INTEGER NOT NULL,
    object_key TEXT    NOT NULL,
    kind       TEXT    NOT NULL CHECK (kind IN ('missing', 'damaged', 'unknown_key',
                                                 'mismatch', 'read_failed', 'foreign_header')),
    found_at   INTEGER NOT NULL,
    PRIMARY KEY (pass_id, object_key)
) WITHOUT ROWID;

CREATE TABLE files_crypt_inflight (
    pass_id      INTEGER NOT NULL,
    object_key   TEXT    NOT NULL,
    old_version  TEXT    NOT NULL DEFAULT '', -- the VersionID the promotion replaces; '' none
    temp_version TEXT    NOT NULL DEFAULT '', -- the temporary's VersionID; '' none
    PRIMARY KEY (pass_id, object_key)
) WITHOUT ROWID;

-- The row is never removed, and a second row is never added (id = 1).
-- +goose StatementBegin
CREATE TRIGGER files_crypt_keep_row BEFORE DELETE ON files_crypt
BEGIN
    SELECT RAISE(ABORT, 'files_crypt: the row is kept');
END;
-- +goose StatementEnd

-- A pass never jumps: off -> encrypting -> on -> decrypting -> off. A pass
-- stopped on problems may turn back (encrypting <-> decrypting, a new
-- pass), and the restore may go back to where a pass started (it writes
-- the archive's row whole).
-- +goose StatementBegin
CREATE TRIGGER files_crypt_state_steps BEFORE UPDATE OF state ON files_crypt
WHEN NEW.state <> OLD.state AND NOT (
       (OLD.state = 'off'        AND NEW.state = 'encrypting')
    OR (OLD.state = 'encrypting' AND NEW.state IN ('on', 'off', 'decrypting'))
    OR (OLD.state = 'on'         AND NEW.state = 'decrypting')
    OR (OLD.state = 'decrypting' AND NEW.state IN ('off', 'on', 'encrypting')))
BEGIN
    SELECT RAISE(ABORT, 'files_crypt: state change not allowed');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER files_crypt_state_steps;
DROP TRIGGER files_crypt_keep_row;
DROP TABLE files_crypt_inflight;
DROP TABLE files_crypt_problems;
DROP TABLE files_crypt_keys;
DROP TABLE files_crypt;
