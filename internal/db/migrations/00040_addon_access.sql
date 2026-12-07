-- Who may use each component that serves people (#78). No row in
-- addon_access: everyone (the default, so nothing changes after the
-- update). A row: only the entries below, none meaning nobody.
-- +goose Up
CREATE TABLE addon_access (
    addon_id   TEXT    PRIMARY KEY
        CHECK (length(addon_id) BETWEEN 2 AND 24 AND addon_id GLOB '[a-z]*' AND addon_id NOT GLOB '*[^a-z0-9]*'),
    updated_at INTEGER NOT NULL
);

CREATE TABLE addon_access_entries (
    addon_id       TEXT    NOT NULL REFERENCES addon_access (addon_id) ON DELETE CASCADE,
    principal_type TEXT    NOT NULL CHECK (principal_type IN ('user', 'group')),
    principal_id   INTEGER NOT NULL CHECK (principal_id > 0),
    PRIMARY KEY (addon_id, principal_type, principal_id)
) WITHOUT ROWID;
CREATE INDEX addon_access_entries_principal ON addon_access_entries (principal_type, principal_id);

-- +goose StatementBegin
CREATE TRIGGER users_delete_addon_access AFTER DELETE ON users
BEGIN
    DELETE FROM addon_access_entries WHERE principal_type = 'user' AND principal_id = OLD.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER groups_delete_addon_access AFTER DELETE ON groups
BEGIN
    DELETE FROM addon_access_entries WHERE principal_type = 'group' AND principal_id = OLD.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER groups_insert_forget_addon_access AFTER INSERT ON groups
BEGIN
    DELETE FROM addon_access_entries WHERE principal_type = 'group' AND principal_id = NEW.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER groups_insert_forget_addon_access;
DROP TRIGGER groups_delete_addon_access;
DROP TRIGGER users_delete_addon_access;
DROP INDEX addon_access_entries_principal;
DROP TABLE addon_access_entries;
DROP TABLE addon_access;
