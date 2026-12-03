-- The orphan sweep (internal/api/orphans.go) asks, for each stored object,
-- whether a history event still names it: an index, so that question does
-- not read the whole history. Only an addition.
-- +goose Up
CREATE INDEX node_events_object_key ON node_events (object_key) WHERE object_key IS NOT NULL;
-- +goose Down
DROP INDEX node_events_object_key;
