-- Addons (v0.2): one row per addon ever added to this installation. A
-- removed addon keeps its row (state 'removed'), so its id, its settings and
-- the links it made stay known if it is added again. The id is also the
-- prefix of its tables (a_<id>_*) and of its secrets (addon.<id>.): it
-- matches ^[a-z][a-z0-9]{1,23}$, checked here without a regexp function.
-- settings is a JSON object and never holds a secret (secrets live in the
-- vault). Only an addition.

-- +goose Up
CREATE TABLE addons (
    id         TEXT    PRIMARY KEY
        CHECK (length(id) BETWEEN 2 AND 24 AND id GLOB '[a-z]*' AND id NOT GLOB '*[^a-z0-9]*'),
    state      TEXT    NOT NULL DEFAULT 'added' CHECK (state IN ('added', 'removed')),
    settings   TEXT    NOT NULL DEFAULT '{}'
        CHECK (json_valid(settings) AND json_type(settings) = 'object'),
    last_error TEXT,
    added_at   INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);

-- +goose Down
DROP TABLE addons;
