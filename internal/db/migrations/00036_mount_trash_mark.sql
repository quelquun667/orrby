-- +goose Up
-- The secret of the mark file Orrby writes in the .trash of a mounted space
-- (.trash/.orrby-trash-mark): a .trash without it is not Orrby's, even one
-- named exactly .trash, made again on the disk by someone who removed
-- Orrby's (#329). NULL until the first trash in that space since this
-- column; it never changes once set.
ALTER TABLE mounts ADD COLUMN trash_mark TEXT CHECK (trash_mark IS NULL OR length(trash_mark) = 64);

-- +goose Down
ALTER TABLE mounts DROP COLUMN trash_mark;
