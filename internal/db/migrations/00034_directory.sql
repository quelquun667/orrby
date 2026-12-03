-- The core's identity layer for directory (LDAP) and SSO (OpenID Connect)
-- accounts (v0.7, #303). Only additions (#80): columns, two tables, two
-- indexes and a trigger; no data is rewritten.
--
-- users:
--   display_name, email   what the directory or the provider says, bounded;
--   disabled_by           who disabled the account: 'admin' (an Orrby
--                         administrator) or 'directory' (the sync). NULL on
--                         an account disabled before 0.7 reads as 'admin':
--                         the sync only enables again what it disabled;
--   directory_seen_at     the last sync that found the account;
--   directory_missing_since  the first sync that did not find it (the
--                         "Gone from the directory" list); NULL once seen;
--   directory_sid         objectSid, for the import of Windows rights;
--   must_change_password  set by `orrby admin reset-password`.
-- groups: the same three directory columns.
--
-- user_identities links an account (local, ldap or oidc) to an SSO
-- identity, always by (issuer, subject), never by email or name. An
-- account created by the SSO has source 'oidc' and external_id = hex
-- SHA-256 of issuer + "\n" + subject (the users CHECK needs one).
--
-- directory_conflicts holds the directory accounts and groups whose name is
-- taken in Orrby: never merged automatically, an administrator decides
-- (link, rename the local one, ignore). Deleting the local account deletes
-- its conflicts (trigger below), like users_delete_acl.
--
-- groups.source is left as it is (no 'oidc'): adding it would rebuild the
-- table, which #80 forbids.

-- +goose Up
ALTER TABLE users ADD COLUMN display_name TEXT CHECK (display_name IS NULL OR length(display_name) <= 256);
ALTER TABLE users ADD COLUMN email TEXT CHECK (email IS NULL OR length(email) <= 320);
ALTER TABLE users ADD COLUMN disabled_by TEXT CHECK (disabled_by IS NULL OR disabled_by IN ('admin', 'directory'));
ALTER TABLE users ADD COLUMN directory_seen_at INTEGER;
ALTER TABLE users ADD COLUMN directory_missing_since INTEGER;
ALTER TABLE users ADD COLUMN directory_sid TEXT;
ALTER TABLE users ADD COLUMN must_change_password INTEGER NOT NULL DEFAULT 0 CHECK (must_change_password IN (0, 1));
ALTER TABLE groups ADD COLUMN directory_seen_at INTEGER;
ALTER TABLE groups ADD COLUMN directory_missing_since INTEGER;
ALTER TABLE groups ADD COLUMN directory_sid TEXT;
CREATE UNIQUE INDEX users_directory_sid ON users (directory_sid) WHERE directory_sid IS NOT NULL;
CREATE UNIQUE INDEX groups_directory_sid ON groups (directory_sid) WHERE directory_sid IS NOT NULL;

CREATE TABLE user_identities (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    issuer       TEXT    NOT NULL CHECK (length(issuer) BETWEEN 8 AND 512),
    subject      TEXT    NOT NULL CHECK (length(subject) BETWEEN 1 AND 255),
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER,
    UNIQUE (issuer, subject)
);
CREATE INDEX user_identities_user ON user_identities (user_id);

CREATE TABLE directory_conflicts (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    kind        TEXT    NOT NULL CHECK (kind IN ('user', 'group')),
    source      TEXT    NOT NULL CHECK (source IN ('ldap', 'oidc')),
    external_id TEXT    NOT NULL CHECK (length(external_id) BETWEEN 1 AND 512),
    wanted_name TEXT    NOT NULL CHECK (length(wanted_name) BETWEEN 1 AND 256),
    -- The local account or group that holds the name (no foreign key: it
    -- names one of two tables, by kind).
    local_id    INTEGER,
    found_at    INTEGER NOT NULL,
    ignored_at  INTEGER,
    UNIQUE (kind, source, external_id)
);

-- +goose StatementBegin
CREATE TRIGGER users_directory_conflicts_delete AFTER DELETE ON users
BEGIN
    DELETE FROM directory_conflicts WHERE kind = 'user' AND local_id = OLD.id;
END;
-- +goose StatementEnd

-- The brake's memory (internal/directory.HoldReasons): the accounts each
-- applied sync disabled or took out of a group the directory no longer
-- lists, kept 24 hours, so that the same done by small steps is held too.
CREATE TABLE directory_sync_changes (
    id       INTEGER PRIMARY KEY,
    at       INTEGER NOT NULL,
    accounts INTEGER NOT NULL CHECK (accounts > 0)
);
CREATE INDEX directory_sync_changes_at ON directory_sync_changes (at);

-- +goose Down
DROP TABLE directory_sync_changes;
DROP TRIGGER users_directory_conflicts_delete;
DROP TABLE directory_conflicts;
DROP TABLE user_identities;
DROP INDEX groups_directory_sid;
DROP INDEX users_directory_sid;
ALTER TABLE groups DROP COLUMN directory_sid;
ALTER TABLE groups DROP COLUMN directory_missing_since;
ALTER TABLE groups DROP COLUMN directory_seen_at;
ALTER TABLE users DROP COLUMN must_change_password;
ALTER TABLE users DROP COLUMN directory_sid;
ALTER TABLE users DROP COLUMN directory_missing_since;
ALTER TABLE users DROP COLUMN directory_seen_at;
ALTER TABLE users DROP COLUMN disabled_by;
ALTER TABLE users DROP COLUMN email;
ALTER TABLE users DROP COLUMN display_name;
