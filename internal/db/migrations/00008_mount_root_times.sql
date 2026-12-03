-- +goose Up
-- The root of a mounted space keeps the times of its last scan from a
-- listing, as the folders do in nodes (fs_mtime_ns, fs_ctime_ns): a listing
-- of the root scans it only when they changed (decision 3 of phase 3bis).
ALTER TABLE mounts ADD COLUMN root_mtime_ns INTEGER;
ALTER TABLE mounts ADD COLUMN root_ctime_ns INTEGER;

-- +goose Down
ALTER TABLE mounts DROP COLUMN root_ctime_ns;
ALTER TABLE mounts DROP COLUMN root_mtime_ns;
