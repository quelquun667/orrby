-- Initial schema (v0.1). Times are Unix seconds (UTC); booleans are 0 or 1.

-- +goose Up

-- People. A local account has no external_id; directory accounts (LDAP, OIDC)
-- have an external_id and no password hash.
CREATE TABLE users (
    id            INTEGER PRIMARY KEY,
    username      TEXT    NOT NULL COLLATE NOCASE UNIQUE CHECK (username <> ''),
    password_hash TEXT,
    is_admin      BOOLEAN NOT NULL DEFAULT 0 CHECK (is_admin IN (0, 1)),
    disabled      BOOLEAN NOT NULL DEFAULT 0 CHECK (disabled IN (0, 1)),
    source        TEXT    NOT NULL DEFAULT 'local' CHECK (source IN ('local', 'ldap', 'oidc')),
    external_id   TEXT,
    quota_bytes   INTEGER CHECK (quota_bytes IS NULL OR quota_bytes >= 0),
    created_at    INTEGER NOT NULL DEFAULT (unixepoch()),
    CHECK ((source = 'local' AND external_id IS NULL)
        OR (source <> 'local' AND external_id IS NOT NULL AND password_hash IS NULL)),
    UNIQUE (source, external_id)
);

-- Sessions are looked up by the hash of the cookie token, never the token.
CREATE TABLE sessions (
    id         INTEGER PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash BLOB    NOT NULL UNIQUE,
    expires_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    user_agent TEXT    NOT NULL DEFAULT '',
    ip         TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX sessions_user_id ON sessions (user_id);
CREATE INDEX sessions_expires_at ON sessions (expires_at);

-- A managed space with an owner is that user's personal space; a managed space
-- without one is shared. A mounted space indexes an existing folder (root_path).
-- Deleting a user who still owns a space is refused: the files go first.
CREATE TABLE spaces (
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

CREATE TABLE groups (
    id          INTEGER PRIMARY KEY,
    name        TEXT    NOT NULL COLLATE NOCASE UNIQUE CHECK (name <> ''),
    source      TEXT    NOT NULL DEFAULT 'local' CHECK (source IN ('local', 'ldap')),
    external_id TEXT,
    created_at  INTEGER NOT NULL DEFAULT (unixepoch()),
    CHECK ((source = 'local') = (external_id IS NULL)),
    UNIQUE (source, external_id)
);

CREATE TABLE group_members (
    group_id INTEGER NOT NULL REFERENCES groups (id) ON DELETE CASCADE,
    user_id  INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    PRIMARY KEY (group_id, user_id)
) WITHOUT ROWID;
CREATE INDEX group_members_user_id ON group_members (user_id);

-- Files and folders. parent_id NULL means the node sits at the space root.
-- A parent always belongs to the same space (composite foreign key).
CREATE TABLE nodes (
    id                    TEXT    PRIMARY KEY, -- UUID
    space_id              INTEGER NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
    parent_id             TEXT,
    name                  TEXT    NOT NULL CHECK (name <> '' AND name NOT IN ('.', '..') AND instr(name, '/') = 0),
    is_dir                BOOLEAN NOT NULL CHECK (is_dir IN (0, 1)),
    size                  INTEGER NOT NULL DEFAULT 0 CHECK (size >= 0),
    mime                  TEXT    NOT NULL DEFAULT '',
    object_key            TEXT,    -- managed space: blob key
    rel_path              TEXT,    -- mounted space: path under the root
    mtime                 INTEGER, -- mounted space: modification time on disk
    sha256                TEXT    CHECK (sha256 IS NULL OR length(sha256) = 64),
    created_at            INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at            INTEGER NOT NULL DEFAULT (unixepoch()),
    deleted_at            INTEGER,
    inherit_acl           BOOLEAN NOT NULL DEFAULT 1 CHECK (inherit_acl IN (0, 1)),
    hidden_without_access BOOLEAN NOT NULL DEFAULT 0 CHECK (hidden_without_access IN (0, 1)),
    CHECK (is_dir = 0 OR (object_key IS NULL AND size = 0)),
    CHECK (parent_id IS NULL OR parent_id <> id),
    UNIQUE (space_id, id),
    FOREIGN KEY (space_id, parent_id) REFERENCES nodes (space_id, id) ON DELETE CASCADE
);
-- Sibling names are unique among non-deleted nodes. Two indexes, because
-- NULL parents never collide in a unique index.
CREATE UNIQUE INDEX nodes_sibling_name ON nodes (space_id, parent_id, name)
    WHERE deleted_at IS NULL AND parent_id IS NOT NULL;
CREATE UNIQUE INDEX nodes_root_name ON nodes (space_id, name)
    WHERE deleted_at IS NULL AND parent_id IS NULL;
CREATE INDEX nodes_parent ON nodes (space_id, parent_id);
CREATE INDEX nodes_deleted_at ON nodes (deleted_at) WHERE deleted_at IS NOT NULL;

-- Access entries, on the space root (node_id NULL) or on a node. principal_id
-- is a user or group id; triggers below drop entries of deleted principals.
CREATE TABLE acl_entries (
    id             INTEGER PRIMARY KEY,
    space_id       INTEGER NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
    node_id        TEXT,
    principal_type TEXT    NOT NULL CHECK (principal_type IN ('user', 'group')),
    principal_id   INTEGER NOT NULL,
    level          TEXT    NOT NULL CHECK (level IN ('none', 'drop', 'read', 'write', 'full')),
    UNIQUE (space_id, node_id, principal_type, principal_id),
    FOREIGN KEY (space_id, node_id) REFERENCES nodes (space_id, id) ON DELETE CASCADE
);
-- The table UNIQUE above never matches root entries (NULL node_id).
CREATE UNIQUE INDEX acl_entries_root ON acl_entries (space_id, principal_type, principal_id)
    WHERE node_id IS NULL;
CREATE INDEX acl_entries_node ON acl_entries (space_id, node_id);
CREATE INDEX acl_entries_principal ON acl_entries (principal_type, principal_id);

-- +goose StatementBegin
CREATE TRIGGER users_delete_acl AFTER DELETE ON users
BEGIN
    DELETE FROM acl_entries WHERE principal_type = 'user' AND principal_id = OLD.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER groups_delete_acl AFTER DELETE ON groups
BEGIN
    DELETE FROM acl_entries WHERE principal_type = 'group' AND principal_id = OLD.id;
END;
-- +goose StatementEnd

-- History for the time machine (v0.3), recorded from the start.
CREATE TABLE node_events (
    id            INTEGER PRIMARY KEY,
    node_id       TEXT    NOT NULL,
    space_id      INTEGER NOT NULL,
    type          TEXT    NOT NULL CHECK (type IN ('create', 'update', 'rename', 'move', 'delete', 'restore')),
    old_parent_id TEXT,
    old_name      TEXT,
    object_key    TEXT,
    size          INTEGER,
    at            INTEGER NOT NULL DEFAULT (unixepoch()),
    user_id       INTEGER REFERENCES users (id) ON DELETE SET NULL,
    FOREIGN KEY (space_id, node_id) REFERENCES nodes (space_id, id) ON DELETE CASCADE
);
CREATE INDEX node_events_node ON node_events (space_id, node_id);
CREATE INDEX node_events_space_at ON node_events (space_id, at);
CREATE INDEX node_events_user_id ON node_events (user_id);

CREATE TABLE thumbnails (
    node_id    TEXT    NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    size       INTEGER NOT NULL CHECK (size > 0),
    object_key TEXT    NOT NULL,
    PRIMARY KEY (node_id, size)
) WITHOUT ROWID;

-- Instance settings: setup_done, storage, audience ('personal' or 'team', the
-- setup wizard's "who is it for" step), and so on.
CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    CHECK (key <> 'audience' OR value IN ('personal', 'team'))
) WITHOUT ROWID;

-- +goose Down
DROP TABLE settings;
DROP TABLE thumbnails;
DROP TABLE node_events;
DROP TRIGGER groups_delete_acl;
DROP TRIGGER users_delete_acl;
DROP TABLE acl_entries;
DROP TABLE nodes;
DROP TABLE group_members;
DROP TABLE groups;
DROP TABLE spaces;
DROP TABLE sessions;
DROP TABLE users;
