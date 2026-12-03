-- The last day a repeating event comes back on, included ("until 30 June"),
-- as a date on the wall clock of the event ("2026-06-30"), or '' when it
-- repeats without end. The key of an occurrence is compared with it, so a
-- change of the clocks never moves it. Only an addition: the events that
-- exist repeat without end, as before.

-- +goose Up
ALTER TABLE a_calendar_events ADD COLUMN repeat_until TEXT NOT NULL DEFAULT ''
    CHECK (repeat_until = '' OR length(repeat_until) = 10);

-- +goose Down
ALTER TABLE a_calendar_events DROP COLUMN repeat_until;
