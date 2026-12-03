-- The addons added on this installation (state 'added'), with their stored
-- settings, read at boot by the addon registry (internal/addonhost).
-- name: ListAddedAddons :many
SELECT id, settings FROM addons WHERE state = 'added' ORDER BY id;

-- SetAddonLastError records why an addon is in error (NULL once it starts
-- again). The state column keeps 'added': "error" is the state of the
-- running process, retried at the next start.
-- name: SetAddonLastError :exec
UPDATE addons SET last_error = sqlc.narg(last_error), updated_at = unixepoch()
WHERE id = sqlc.arg(id) AND last_error IS NOT sqlc.narg(last_error);

-- AddonState is the stored state of an addon ('added' or 'removed'); no row
-- when it was never added, or once its data was erased.
-- name: AddonState :one
SELECT state FROM addons WHERE id = sqlc.arg(id);

-- MarkAddonAdded adds an addon, or adds back one removed with its data kept
-- (its settings are kept too), and returns its stored settings. added_at is
-- when it was last added: adding back a removed addon sets it again, adding
-- one that is added (to start it again after an error) keeps it. Adding back
-- always moves it forward, a second at least, even within the second it was
-- last added: an erase chosen before tells the row added again since by it.
-- name: MarkAddonAdded :one
INSERT INTO addons (id) VALUES (sqlc.arg(id))
ON CONFLICT (id) DO UPDATE SET
    state = 'added',
    added_at = CASE WHEN addons.state = 'removed' THEN max(unixepoch(), addons.added_at + 1) ELSE addons.added_at END,
    updated_at = unixepoch()
RETURNING settings;

-- MarkAddonRemoved removes an addon and keeps its data: its tables, links
-- and settings stay, and adding it again brings them back.
-- name: MarkAddonRemoved :exec
UPDATE addons SET state = 'removed', last_error = NULL, updated_at = unixepoch()
WHERE id = sqlc.arg(id);

-- ListAddons lists every addons row (added or removed with its data kept),
-- for Administration > Components; an addon without a row was never added,
-- or was erased.
-- name: ListAddons :many
SELECT id, state, last_error, added_at FROM addons ORDER BY id;
