-- Teams (v0.6, issue #271): quotas of people, groups and team spaces, file
-- type rules, the audit log, personal API tokens, the password rules, and
-- the clean-up of rows naming a deleted group or person. Only additions.
--
-- Quotas (owner's decision, 2026-11-25: quotas per department, such as HR or
-- Accounting). A file of a team space (a managed space without an owner)
-- counts in the space's quota, never in the uploader's; a file of a personal
-- space counts in its owner's. A group's quota is the default of each of its
-- members, not a pool they share. The decision itself (the effective limit,
-- the alert, block or warn) is a pure function of the quotas issue (#274);
-- the columns only hold the settings:
--  - quota_bytes: the limit. users.quota_bytes already exists (NULL: no limit
--    of its own); on groups NULL means this group sets no default; on spaces
--    NULL means no quota ("No quota" in the mockup);
--  - quota_unlimited (users, groups): 1 means no limit at all, whatever the
--    groups or the server's default say ("No quota" for one person, or a
--    group that lifts the limit of its members); it never goes with a
--    quota_bytes;
--  - quota_alert_percent: the alert threshold, 1 to 100; NULL takes the
--    server's (settings key quota_alert_percent);
--  - quota_full_mode: what happens at 100 %, 'block' (uploads refused, the
--    person can still read, download and delete) or 'warn' (uploads go on,
--    past the quota); NULL takes the server's (key quota_full_mode).
--
-- Passwords (owner's decision, 2026-11-25): the rule applies when a password
-- is set or changed. A password set before the rule changed is only flagged:
-- at sign-in (the only moment the server sees it) the rule is checked, and
-- password_outside_rule_at keeps when it was found outside it (NULL when it
-- follows it), so that the person is asked to change it, never blocked; the
-- next change clears it. password_changed_at is when the password was last
-- set (NULL: before v0.6). The rules live in settings (keys below).

-- +goose Up
ALTER TABLE users ADD COLUMN quota_unlimited BOOLEAN NOT NULL DEFAULT 0
    CHECK (quota_unlimited IN (0, 1) AND (quota_unlimited = 0 OR quota_bytes IS NULL));
ALTER TABLE users ADD COLUMN quota_alert_percent INTEGER
    CHECK (quota_alert_percent IS NULL OR quota_alert_percent BETWEEN 1 AND 100);
ALTER TABLE users ADD COLUMN quota_full_mode TEXT
    CHECK (quota_full_mode IS NULL OR quota_full_mode IN ('block', 'warn'));
ALTER TABLE users ADD COLUMN password_changed_at INTEGER;
ALTER TABLE users ADD COLUMN password_outside_rule_at INTEGER;

ALTER TABLE groups ADD COLUMN quota_bytes INTEGER
    CHECK (quota_bytes IS NULL OR quota_bytes >= 0);
ALTER TABLE groups ADD COLUMN quota_unlimited BOOLEAN NOT NULL DEFAULT 0
    CHECK (quota_unlimited IN (0, 1) AND (quota_unlimited = 0 OR quota_bytes IS NULL));
ALTER TABLE groups ADD COLUMN quota_alert_percent INTEGER
    CHECK (quota_alert_percent IS NULL OR quota_alert_percent BETWEEN 1 AND 100);
ALTER TABLE groups ADD COLUMN quota_full_mode TEXT
    CHECK (quota_full_mode IS NULL OR quota_full_mode IN ('block', 'warn'));

-- A personal space counts in its owner's quota and a mounted space in none:
-- only a team space (managed, no owner) may carry a quota.
ALTER TABLE spaces ADD COLUMN quota_bytes INTEGER
    CHECK (quota_bytes IS NULL OR (quota_bytes >= 0 AND type = 'managed' AND owner_id IS NULL));
ALTER TABLE spaces ADD COLUMN quota_alert_percent INTEGER
    CHECK (quota_alert_percent IS NULL OR quota_alert_percent BETWEEN 1 AND 100);
ALTER TABLE spaces ADD COLUMN quota_full_mode TEXT
    CHECK (quota_full_mode IS NULL OR quota_full_mode IN ('block', 'warn'));
-- Deleting a team space is a soft delete (owner's decision, 2026-11-25):
-- deleted_at is when an administrator deleted it. The space then shows
-- nowhere and counts in no quota; an administrator can restore it for 30
-- days, then the hourly clean-up purges it (the spaces issue, #272). Only a
-- team space is deleted this way: a personal space goes with its account.
ALTER TABLE spaces ADD COLUMN deleted_at INTEGER
    CHECK (deleted_at IS NULL OR (type = 'managed' AND owner_id IS NULL));
CREATE INDEX spaces_deleted ON spaces (deleted_at) WHERE deleted_at IS NOT NULL;

-- File type rules (#274): an extension (lower case, without the dot, as
-- "exe" or "tar.gz") or a MIME type (lower case, "application/x-msdownload",
-- or a family as "video/*"), allowed or denied, for the whole server, a
-- group (its members, wherever they upload) or a team space (whoever
-- uploads there). How rules combine is the quotas issue's pure function.
-- A group or a space deleted takes its rules (foreign keys): a group id
-- given again never finds the old group's rules.
CREATE TABLE file_type_rules (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    scope      TEXT    NOT NULL CHECK (scope IN ('server', 'group', 'space')),
    group_id   INTEGER REFERENCES groups (id) ON DELETE CASCADE,
    space_id   INTEGER REFERENCES spaces (id) ON DELETE CASCADE,
    kind       TEXT    NOT NULL CHECK (kind IN ('extension', 'mime')),
    pattern    TEXT    NOT NULL CHECK (pattern = lower(pattern) AND pattern = trim(pattern)
                                       AND length(pattern) BETWEEN 1 AND 127),
    effect     TEXT    NOT NULL CHECK (effect IN ('allow', 'deny')),
    created_at INTEGER NOT NULL,
    CHECK ((scope = 'server' AND group_id IS NULL AND space_id IS NULL)
        OR (scope = 'group' AND group_id IS NOT NULL AND space_id IS NULL)
        OR (scope = 'space' AND space_id IS NOT NULL AND group_id IS NULL)),
    CHECK ((kind = 'extension' AND length(pattern) <= 32 AND instr(pattern, '/') = 0
            AND substr(pattern, 1, 1) <> '.' AND substr(pattern, -1, 1) <> '.')
        OR (kind = 'mime' AND instr(pattern, '/') > 1 AND substr(pattern, -1, 1) <> '/'))
);
-- One rule per pattern and place (a NULL never collides in a UNIQUE, hence
-- the ifnull).
CREATE UNIQUE INDEX file_type_rules_unique
    ON file_type_rules (scope, ifnull(group_id, 0), ifnull(space_id, 0), kind, pattern);
CREATE INDEX file_type_rules_group ON file_type_rules (group_id) WHERE group_id IS NOT NULL;
CREATE INDEX file_type_rules_space ON file_type_rules (space_id) WHERE space_id IS NOT NULL;

-- A rule of scope 'space' names a team space (managed, without an owner),
-- never a personal nor a mounted one, as the quota of a space does (a
-- trigger: a CHECK cannot read the spaces table).
-- +goose StatementBegin
CREATE TRIGGER file_type_rules_team_space_insert BEFORE INSERT ON file_type_rules
WHEN NEW.space_id IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM spaces WHERE id = NEW.space_id AND type = 'managed' AND owner_id IS NULL)
BEGIN
    SELECT RAISE(ABORT, 'a file type rule names a team space only');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER file_type_rules_team_space_update BEFORE UPDATE OF space_id ON file_type_rules
WHEN NEW.space_id IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM spaces WHERE id = NEW.space_id AND type = 'managed' AND owner_id IS NULL)
BEGIN
    SELECT RAISE(ABORT, 'a file type rule names a team space only');
END;
-- +goose StatementEnd

-- The audit log (#277): who did what, to what, from where, when. Visible to
-- administrators only, kept 180 days by default (settings key
-- audit_retention_days; owner's decision, 2026-11-25). Never a file's
-- content nor a secret (a password, a token, a key): details holds small
-- facts (an old and a new quota, a level), as a JSON object.
--
-- The row keeps names as they were (actor_name, target_label, space_name),
-- and no foreign key, on purpose: the log outlives the account, the group,
-- the space or the file it tells about. Account and space ids are never
-- given out twice (AUTOINCREMENT); a group id can be (groups is not
-- AUTOINCREMENT), so a group target is told by its label, never joined to
-- the groups of today. actor_id NULL: nobody signed in (a failed sign-in
-- for an unknown name, a link's visitor, the server itself).
--
-- A row is never changed (trigger audit_log_no_update); only the retention
-- purge deletes rows.
--
-- area is the part of the action before the dot (the Journal's "Kind of
-- action" filter), computed, never written. The Journal pages by id, newest
-- first; each filter has its index ending with id, so that a page of a rare
-- person, space or kind, or a deep page, is a search, never a scan of the
-- log (internal/audit.List picks the query; TestListUsesAnIndex).
CREATE TABLE audit_log (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    at           INTEGER NOT NULL,
    actor_id     INTEGER,
    actor_name   TEXT    NOT NULL DEFAULT '' CHECK (length(actor_name) <= 64),
    action       TEXT    NOT NULL CHECK (length(action) BETWEEN 3 AND 64
                                         AND action GLOB '[a-z]*.[a-z]*'
                                         AND action NOT GLOB '*[^a-z0-9_.]*'),
    area         TEXT    GENERATED ALWAYS AS (substr(action, 1, instr(action, '.') - 1)) VIRTUAL,
    target_kind  TEXT    NOT NULL DEFAULT '' CHECK (target_kind IN ('', 'user', 'group', 'space', 'node',
                                                    'link', 'token', 'setting', 'addon', 'storage', 'mount')),
    target_id    TEXT    NOT NULL DEFAULT '' CHECK (length(target_id) <= 64),
    target_label TEXT    NOT NULL DEFAULT '' CHECK (length(target_label) <= 256),
    space_id     INTEGER,
    space_name   TEXT    NOT NULL DEFAULT '' CHECK (length(space_name) <= 256),
    ip           TEXT    NOT NULL DEFAULT '' CHECK (length(ip) <= 64),
    details      TEXT    NOT NULL DEFAULT '{}' CHECK (length(details) <= 4096 AND json_valid(details)
                                                      AND json_type(details) = 'object'),
    CHECK (target_kind <> '' OR (target_id = '' AND target_label = ''))
);
-- audit_log_at serves the retention purge.
CREATE INDEX audit_log_at ON audit_log (at);
CREATE INDEX audit_log_actor ON audit_log (actor_id, id) WHERE actor_id IS NOT NULL;
CREATE INDEX audit_log_area ON audit_log (area, id);
CREATE INDEX audit_log_space ON audit_log (space_id, id) WHERE space_id IS NOT NULL;

-- +goose StatementBegin
CREATE TRIGGER audit_log_no_update BEFORE UPDATE ON audit_log
BEGIN
    SELECT RAISE(ABORT, 'audit_log rows are never changed');
END;
-- +goose StatementEnd

-- Personal API tokens (#276): the token is shown once; the row keeps its
-- SHA-256 only (the lookup key, as sessions do), never the token. scope
-- 'read' or 'read_write', never the administration nor the account's own
-- routes. 90 days by default and one year at most (366 days, for a leap
-- year), never "never" (owner's decision, 2026-11-25). revoked_at is set
-- once, by the person or an administrator. Deleting the account takes its
-- tokens.
CREATE TABLE api_tokens (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT    NOT NULL CHECK (name = trim(name) AND length(name) BETWEEN 1 AND 80),
    token_hash   BLOB    NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    scope        TEXT    NOT NULL CHECK (scope IN ('read', 'read_write')),
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL CHECK (expires_at > created_at AND expires_at - created_at <= 31622400),
    last_used_at INTEGER,
    revoked_at   INTEGER
);
CREATE INDEX api_tokens_user ON api_tokens (user_id, id);

-- Settings of the teams, keys of the settings table. None is written: a
-- key not there reads as its default (the code holds the defaults, and the
-- contract, web/src/lib/api/types.ts, lists them), so that an installation
-- refused at its setup still has an empty settings table, and an upgrade
-- keeps the rules of 0.5.0: accounts 10 characters of any kind
-- (auth.PasswordMin), links 8 with the four kinds (sharing.MinPasswordRunes,
-- sharing.PasswordStrong). The kinds are an upper-case letter, a lower-case
-- letter, a digit and a special character, '1' required, '0' not.
--  - password_accounts_min_length (default 10), password_accounts_upper,
--    _lower, _digit, _special (default '0'); password_links_min_length
--    (default 8), password_links_upper, _lower, _digit, _special (default
--    '1'); a minimum length from 8 to 128;
--  - password_flag_outside_rule (default '1'): '1' asks a person whose
--    password no longer follows the rule to change it at sign-in, '0' stops
--    asking;
--  - audit_retention_days (default 180): 30 to 3650 days;
--  - quota_alert_percent (default 90, 1 to 100) and quota_full_mode
--    (default 'block', or 'warn'): the server's alert threshold and what
--    happens at 100 %;
--  - quota_default_bytes (default: none): the quota of a person whose own
--    setting and groups set none, digits only, at most 15 (under 2^53, the
--    largest whole number the web app reads exactly).
-- The triggers below refuse a value outside these rules, whoever writes it.

-- +goose StatementBegin
CREATE TRIGGER settings_teams_insert BEFORE INSERT ON settings
WHEN (NEW.key IN ('password_accounts_min_length', 'password_links_min_length')
      AND NOT (NEW.value <> '' AND NEW.value NOT GLOB '*[^0-9]*' AND length(NEW.value) <= 3
               AND CAST(NEW.value AS INTEGER) BETWEEN 8 AND 128))
  OR (NEW.key IN ('password_accounts_upper', 'password_accounts_lower', 'password_accounts_digit',
                  'password_accounts_special', 'password_links_upper', 'password_links_lower',
                  'password_links_digit', 'password_links_special', 'password_flag_outside_rule')
      AND NEW.value NOT IN ('0', '1'))
  OR (NEW.key = 'audit_retention_days'
      AND NOT (NEW.value <> '' AND NEW.value NOT GLOB '*[^0-9]*' AND length(NEW.value) <= 4
               AND CAST(NEW.value AS INTEGER) BETWEEN 30 AND 3650))
  OR (NEW.key = 'quota_alert_percent'
      AND NOT (NEW.value <> '' AND NEW.value NOT GLOB '*[^0-9]*' AND length(NEW.value) <= 3
               AND CAST(NEW.value AS INTEGER) BETWEEN 1 AND 100))
  OR (NEW.key = 'quota_full_mode' AND NEW.value NOT IN ('block', 'warn'))
  OR (NEW.key = 'quota_default_bytes'
      AND NOT (NEW.value <> '' AND NEW.value NOT GLOB '*[^0-9]*' AND length(NEW.value) <= 15))
BEGIN
    SELECT RAISE(ABORT, 'invalid value for a teams setting');
END;
-- +goose StatementEnd

-- The same rules on a change (SetSetting's upsert runs UPDATE triggers), on
-- the whole row: renaming a key onto a key of the teams is checked too.
-- +goose StatementBegin
CREATE TRIGGER settings_teams_update BEFORE UPDATE ON settings
WHEN (NEW.key IN ('password_accounts_min_length', 'password_links_min_length')
      AND NOT (NEW.value <> '' AND NEW.value NOT GLOB '*[^0-9]*' AND length(NEW.value) <= 3
               AND CAST(NEW.value AS INTEGER) BETWEEN 8 AND 128))
  OR (NEW.key IN ('password_accounts_upper', 'password_accounts_lower', 'password_accounts_digit',
                  'password_accounts_special', 'password_links_upper', 'password_links_lower',
                  'password_links_digit', 'password_links_special', 'password_flag_outside_rule')
      AND NEW.value NOT IN ('0', '1'))
  OR (NEW.key = 'audit_retention_days'
      AND NOT (NEW.value <> '' AND NEW.value NOT GLOB '*[^0-9]*' AND length(NEW.value) <= 4
               AND CAST(NEW.value AS INTEGER) BETWEEN 30 AND 3650))
  OR (NEW.key = 'quota_alert_percent'
      AND NOT (NEW.value <> '' AND NEW.value NOT GLOB '*[^0-9]*' AND length(NEW.value) <= 3
               AND CAST(NEW.value AS INTEGER) BETWEEN 1 AND 100))
  OR (NEW.key = 'quota_full_mode' AND NEW.value NOT IN ('block', 'warn'))
  OR (NEW.key = 'quota_default_bytes'
      AND NOT (NEW.value <> '' AND NEW.value NOT GLOB '*[^0-9]*' AND length(NEW.value) <= 15))
BEGIN
    SELECT RAISE(ABORT, 'invalid value for a teams setting');
END;
-- +goose StatementEnd

-- Rows naming a group or a person by id without a foreign key. acl_entries
-- has its triggers since 00001; link_permissions (00030) had none, so a
-- deleted group's "Create links" setting stayed. groups.id is not
-- AUTOINCREMENT: SQLite gives the highest id plus one, so deleting the newest
-- group and creating another gives the new one the old id. The delete
-- triggers drop the rows of the deleted principal; the insert trigger on
-- groups drops any row still naming the new group's id (left by a database
-- that deleted a group before this version, or written while a trigger was
-- missing), so a new group never inherits an old one's settings or access.
-- Account ids are never given out twice (00013), so users needs no insert
-- trigger. Choice of the owner: triggers rather than rebuilding groups.
-- share_links.created_by and audit_log.actor_id keep their ids on purpose
-- (a link answers "broken", the log is history).
--
-- Never INSERT OR REPLACE INTO groups: REPLACE deletes the row and inserts
-- it again, so groups_insert_forget_old_id drops the access and the link
-- settings of a group that still exists. A synchronisation (the directory
-- of v0.7, AD/LDAP) writes INSERT ... ON CONFLICT (id) DO UPDATE, which runs
-- no insert trigger on an existing group.

-- +goose StatementBegin
CREATE TRIGGER users_delete_link_permissions AFTER DELETE ON users
BEGIN
    DELETE FROM link_permissions WHERE principal_kind = 'user' AND principal_id = OLD.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER groups_delete_link_permissions AFTER DELETE ON groups
BEGIN
    DELETE FROM link_permissions WHERE principal_kind = 'group' AND principal_id = OLD.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER groups_insert_forget_old_id AFTER INSERT ON groups
BEGIN
    DELETE FROM link_permissions WHERE principal_kind = 'group' AND principal_id = NEW.id;
    DELETE FROM acl_entries WHERE principal_type = 'group' AND principal_id = NEW.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER groups_insert_forget_old_id;
DROP TRIGGER groups_delete_link_permissions;
DROP TRIGGER users_delete_link_permissions;
DROP TRIGGER settings_teams_update;
DROP TRIGGER settings_teams_insert;
DROP TABLE api_tokens;
DROP TRIGGER audit_log_no_update;
DROP TABLE audit_log;
DROP TRIGGER file_type_rules_team_space_update;
DROP TRIGGER file_type_rules_team_space_insert;
DROP TABLE file_type_rules;
DROP INDEX spaces_deleted;
ALTER TABLE spaces DROP COLUMN deleted_at;
ALTER TABLE spaces DROP COLUMN quota_full_mode;
ALTER TABLE spaces DROP COLUMN quota_alert_percent;
ALTER TABLE spaces DROP COLUMN quota_bytes;
ALTER TABLE groups DROP COLUMN quota_full_mode;
ALTER TABLE groups DROP COLUMN quota_alert_percent;
ALTER TABLE groups DROP COLUMN quota_unlimited;
ALTER TABLE groups DROP COLUMN quota_bytes;
ALTER TABLE users DROP COLUMN password_outside_rule_at;
ALTER TABLE users DROP COLUMN password_changed_at;
ALTER TABLE users DROP COLUMN quota_full_mode;
ALTER TABLE users DROP COLUMN quota_alert_percent;
ALTER TABLE users DROP COLUMN quota_unlimited;
