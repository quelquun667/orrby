-- A series written in UTC is read on UTC's clock (1.14.0, #135): the
-- columns of the events read the 1.13 way are read again once, at the
-- first Start after this migration, and the exceptions Orrby wrote on the
-- old reading are moved to their occurrence (reread.go). This table holds
-- one row once that pass is done; it is created empty, so that a 1.13
-- database restored, or the copy taken before this migration put back,
-- comes here again and is read again. Version 6 also keeps a 1.13 build
-- from mixing both readings: it refuses a newer schema.
--
-- +goose Up
CREATE TABLE a_calendar_utc_reread_done (
    done_at INTEGER NOT NULL
);

-- +goose Down
DROP TABLE a_calendar_utc_reread_done;
