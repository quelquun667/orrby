-- The kind of directory a synced account or group comes from (1.11.0):
-- 'ldap' (the AD/LDAP directory addon) or 'entra' (the Entra ID addon,
-- which reads Microsoft Graph). source stays 'ldap' for both, meaning "a
-- directory's": adding 'entra' to the CHECK of users.source or
-- groups.source would rebuild both tables, which #80 forbids. Only
-- additions: five columns and six triggers; no row is rewritten (SQLite
-- keeps the default in the schema, so every existing row reads 'ldap').
--
-- A local or oidc row reads 'ldap' too, with no meaning: every query that
-- picks a sync's accounts or groups filters source = 'ldap' AND
-- directory_kind = ?, never directory_kind alone. The triggers keep
-- 'entra' on directory rows only, and never turn a directory row of one
-- kind into the other (linking a local or oidc row to 'entra' stays
-- allowed).
--
-- directory_conflicts.directory_kind: the kind of the "To link" row (an
-- oidc row reads 'ldap', with no meaning). The UNIQUE (kind, source,
-- external_id) stays: an Entra object id and an LDAP objectGUID never
-- collide (owner's decision, 2026-12-15: an upsert takes the new kind).
-- directory_conflicts.guest and .origin: an Entra ID guest's row, and the
-- userPrincipalName or mail its name came from (a guest picks its own
-- mail): linking an administrator to a guest's row is refused.

-- +goose Up
ALTER TABLE users ADD COLUMN directory_kind TEXT NOT NULL DEFAULT 'ldap' CHECK (directory_kind IN ('ldap', 'entra'));
ALTER TABLE groups ADD COLUMN directory_kind TEXT NOT NULL DEFAULT 'ldap' CHECK (directory_kind IN ('ldap', 'entra'));
ALTER TABLE directory_conflicts ADD COLUMN directory_kind TEXT NOT NULL DEFAULT 'ldap' CHECK (directory_kind IN ('ldap', 'entra'));
ALTER TABLE directory_conflicts ADD COLUMN guest INTEGER NOT NULL DEFAULT 0 CHECK (guest IN (0, 1));
ALTER TABLE directory_conflicts ADD COLUMN origin TEXT NOT NULL DEFAULT '' CHECK (length(origin) <= 320);

-- +goose StatementBegin
CREATE TRIGGER users_entra_is_directory_insert BEFORE INSERT ON users
WHEN NEW.directory_kind = 'entra' AND NEW.source <> 'ldap'
BEGIN
    SELECT RAISE(ABORT, 'an Entra ID account is a directory account');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER users_entra_is_directory_update BEFORE UPDATE OF source, directory_kind ON users
WHEN NEW.directory_kind = 'entra' AND NEW.source <> 'ldap'
BEGIN
    SELECT RAISE(ABORT, 'an Entra ID account is a directory account');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER groups_entra_is_directory_insert BEFORE INSERT ON groups
WHEN NEW.directory_kind = 'entra' AND NEW.source <> 'ldap'
BEGIN
    SELECT RAISE(ABORT, 'an Entra ID group is a directory group');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER groups_entra_is_directory_update BEFORE UPDATE OF source, directory_kind ON groups
WHEN NEW.directory_kind = 'entra' AND NEW.source <> 'ldap'
BEGIN
    SELECT RAISE(ABORT, 'an Entra ID group is a directory group');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER users_directory_kind_fixed BEFORE UPDATE OF directory_kind ON users
WHEN OLD.source = 'ldap' AND NEW.source = 'ldap' AND OLD.directory_kind <> NEW.directory_kind
BEGIN
    SELECT RAISE(ABORT, 'a directory account keeps its kind of directory');
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER groups_directory_kind_fixed BEFORE UPDATE OF directory_kind ON groups
WHEN OLD.source = 'ldap' AND NEW.source = 'ldap' AND OLD.directory_kind <> NEW.directory_kind
BEGIN
    SELECT RAISE(ABORT, 'a directory group keeps its kind of directory');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER groups_directory_kind_fixed;
DROP TRIGGER users_directory_kind_fixed;
DROP TRIGGER groups_entra_is_directory_update;
DROP TRIGGER groups_entra_is_directory_insert;
DROP TRIGGER users_entra_is_directory_update;
DROP TRIGGER users_entra_is_directory_insert;
ALTER TABLE directory_conflicts DROP COLUMN origin;
ALTER TABLE directory_conflicts DROP COLUMN guest;
ALTER TABLE directory_conflicts DROP COLUMN directory_kind;
ALTER TABLE groups DROP COLUMN directory_kind;
ALTER TABLE users DROP COLUMN directory_kind;
