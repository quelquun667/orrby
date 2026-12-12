-- What a person shares of a component's objects (1.9.0): a calendar or a
-- list of reminders, with accounts and groups, to read or to edit. Kept by
-- the core, which alone knows the groups of a person and deletes the rows
-- of an account or a group in the statement that deletes it. object_id is
-- the component's id of the object (never reused: drawn at random). The
-- owner's rows go with the owner (cascade); an entry's with the account or
-- the group it names (triggers below). No foreign key to addons: the rows
-- of a removed component stay, as its data does.
-- +goose Up
CREATE TABLE addon_shares (
    addon_id       TEXT    NOT NULL
        CHECK (length(addon_id) BETWEEN 2 AND 24 AND addon_id GLOB '[a-z]*' AND addon_id NOT GLOB '*[^a-z0-9]*'),
    object_id      TEXT    NOT NULL CHECK (length(object_id) BETWEEN 1 AND 64),
    owner_id       INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    principal_type TEXT    NOT NULL CHECK (principal_type IN ('user', 'group')),
    principal_id   INTEGER NOT NULL CHECK (principal_id > 0),
    level          TEXT    NOT NULL CHECK (level IN ('read', 'edit')),
    created_at     INTEGER NOT NULL,
    PRIMARY KEY (addon_id, object_id, principal_type, principal_id),
    CHECK (NOT (principal_type = 'user' AND principal_id = owner_id))
) WITHOUT ROWID;
CREATE INDEX addon_shares_principal ON addon_shares (principal_type, principal_id);
CREATE INDEX addon_shares_owner ON addon_shares (owner_id);

-- +goose StatementBegin
CREATE TRIGGER users_delete_addon_shares AFTER DELETE ON users
BEGIN
    DELETE FROM addon_shares WHERE principal_type = 'user' AND principal_id = OLD.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER groups_delete_addon_shares AFTER DELETE ON groups
BEGIN
    DELETE FROM addon_shares WHERE principal_type = 'group' AND principal_id = OLD.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER groups_insert_forget_addon_shares AFTER INSERT ON groups
BEGIN
    DELETE FROM addon_shares WHERE principal_type = 'group' AND principal_id = NEW.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER groups_insert_forget_addon_shares;
DROP TRIGGER groups_delete_addon_shares;
DROP TRIGGER users_delete_addon_shares;
DROP INDEX addon_shares_owner;
DROP INDEX addon_shares_principal;
DROP TABLE addon_shares;
