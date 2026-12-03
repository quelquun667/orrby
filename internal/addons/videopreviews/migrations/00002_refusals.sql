-- How long Orrby has been refusing a video to the queue (a source that does
-- not answer: a mounted share or an S3 bucket that is down): the number of
-- refusals in a row, which doubles the delay between two tries, and the time
-- of the first one (Unix seconds), after which the video is given up. Both
-- go back to 0 when the content changes. Only additions: two columns.

-- +goose Up
ALTER TABLE a_videopreviews_jobs ADD COLUMN refusals INTEGER NOT NULL DEFAULT 0;
ALTER TABLE a_videopreviews_jobs ADD COLUMN refused_since INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE a_videopreviews_jobs DROP COLUMN refused_since;
ALTER TABLE a_videopreviews_jobs DROP COLUMN refusals;
