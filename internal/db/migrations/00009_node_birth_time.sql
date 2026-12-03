-- Birth time of an item of a mounted space (statx STATX_BTIME), in
-- nanoseconds. The inode number alone does not tell an item renamed from a
-- new item that got the inode of one just deleted (ext4 hands a freed inode
-- out again at once): the scanner only takes an inode's node over when the
-- birth times are equal. NULL where the file system keeps none (NFS v3,
-- vfat, some FUSE file systems).

-- +goose Up
ALTER TABLE nodes ADD COLUMN fs_btime_ns INTEGER;

-- +goose Down
ALTER TABLE nodes DROP COLUMN fs_btime_ns;
