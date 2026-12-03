-- Links between an addon's object (a note, an event, a reminder...) and a
-- file or folder (v0.2). The object never holds the node's path, and the
-- node never shows the link. When the node is deleted for good (directly,
-- with its parent folder, with its mounted space or with an account's
-- personal space), the link stays as a witness: node_links_tombstone
-- empties node_id and stamps node_gone_at in the same transaction, before
-- the row goes. A trashed node keeps its links as they are. space_id has no
-- foreign key for the same reason: the witness outlives its space.
-- Only an addition.

-- +goose Up
CREATE TABLE node_links (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    addon_id     TEXT    NOT NULL REFERENCES addons (id),
    object_id    TEXT    NOT NULL CHECK (object_id <> ''),
    -- The trigger below empties it first. ON DELETE SET NULL only changes
    -- the message when the trigger is missing: the CHECK refuses the delete
    -- (with the default action, the foreign key would refuse it instead).
    -- Either way a link never loses its node without a date.
    node_id      TEXT    REFERENCES nodes (id) ON DELETE SET NULL,
    space_id     INTEGER NOT NULL,
    created_by   INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_at   INTEGER NOT NULL DEFAULT (unixepoch()),
    node_gone_at INTEGER,
    CHECK ((node_id IS NULL) = (node_gone_at IS NOT NULL))
);
-- Also serves the lookups by (addon_id, object_id): one index, not two.
CREATE UNIQUE INDEX node_links_object ON node_links (addon_id, object_id, node_id);
CREATE INDEX node_links_node ON node_links (node_id);

-- +goose StatementBegin
CREATE TRIGGER node_links_tombstone BEFORE DELETE ON nodes
BEGIN
    UPDATE node_links SET node_id = NULL, node_gone_at = unixepoch() WHERE node_id = OLD.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER node_links_tombstone;
DROP TABLE node_links;
