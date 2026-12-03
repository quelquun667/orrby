-- Share links and drop links (v0.5, issues #245 and #246), and the
-- permission "Create links" (owner's decision, 2026-11-22). Only additions.
--
-- share_links holds both kinds: `share` shows a file or a folder to anyone
-- holding the link, `drop` lets anyone upload into a folder. The token (128
-- random bits, 22 base64url characters) is never stored in clear: the row
-- keeps its SHA-256 (token_hash, the lookup key, as sessions do) and the
-- token itself is sealed in the secret store under `link.<id>`, so that the
-- owner can copy the link again.
--
-- node_id and created_by carry no foreign key on purpose: a node deleted for
-- good, or an account deleted, leaves the row, and the link answers as
-- unavailable (state `deleted` or `broken`); ids are never reused
-- (AUTOINCREMENT, migration 00013). The link acts with its creator's rights,
-- checked at every request (internal/sharing.Usable).
--
-- Dates are Unix seconds. expires_at NULL never expires; disabled_at is set
-- once, for good. password_hash is an argon2id PHC string (auth.HashPassword)
-- or NULL. downloads counts the share link's downloads (a whole file or a
-- zip, once each); files_received and last_received_at the drop link's.
--
-- link_permissions keeps the setting of "Create links" of a person or a
-- group; no row means `default` (their groups, then the server's default,
-- settings key `link_creation_default`). The setup's audience gives that
-- default: an installation that moves to this version gets it written from
-- its audience (personal: everyone, team: allowed_only); a new one gets it
-- from the setup (the API reads the audience while the key is not written).

-- +goose Up
CREATE TABLE share_links (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    kind             TEXT    NOT NULL CHECK (kind IN ('share', 'drop')),
    token_hash       BLOB    NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    node_id          TEXT    NOT NULL,
    created_by       INTEGER NOT NULL,
    created_at       INTEGER NOT NULL,
    expires_at       INTEGER,
    password_hash    TEXT,
    max_downloads    INTEGER CHECK (max_downloads IS NULL OR max_downloads > 0),
    downloads        INTEGER NOT NULL DEFAULT 0 CHECK (downloads >= 0),
    max_files        INTEGER CHECK (max_files IS NULL OR max_files > 0),
    max_file_bytes   INTEGER CHECK (max_file_bytes IS NULL OR max_file_bytes > 0),
    files_received   INTEGER NOT NULL DEFAULT 0 CHECK (files_received >= 0),
    last_received_at INTEGER,
    disabled_at      INTEGER
);

-- The owner's list (newest first) and the explorer's mark.
CREATE INDEX share_links_creator ON share_links (created_by, id);
-- The links of one item (the Share dialog of an item already shared).
CREATE INDEX share_links_node ON share_links (node_id);

CREATE TABLE link_permissions (
    principal_kind TEXT    NOT NULL CHECK (principal_kind IN ('user', 'group')),
    principal_id   INTEGER NOT NULL,
    setting        TEXT    NOT NULL CHECK (setting IN ('allowed', 'forbidden')),
    PRIMARY KEY (principal_kind, principal_id)
) WITHOUT ROWID;

INSERT INTO settings (key, value)
SELECT 'link_creation_default', CASE value WHEN 'team' THEN 'allowed_only' ELSE 'everyone' END
FROM settings WHERE key = 'audience'
ON CONFLICT (key) DO NOTHING;

-- +goose Down
DELETE FROM settings WHERE key = 'link_creation_default';
DROP TABLE link_permissions;
DROP TABLE share_links;
