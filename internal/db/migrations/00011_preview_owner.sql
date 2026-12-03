-- Previews: whose files each job reads, so the worker takes the jobs of
-- each owner in turn (ClaimPreviewJob): a thousand photos sent by one
-- person do not hold back the one image of another. Only additions.

-- +goose Up

-- owner is 'u<id>' for a personal space, 's<id>' for a space without an
-- owner (a team space, a mounted folder).
ALTER TABLE preview_jobs ADD COLUMN owner TEXT NOT NULL DEFAULT '';

CREATE INDEX preview_jobs_owner ON preview_jobs (running, owner, id);

-- +goose StatementBegin
CREATE TRIGGER preview_jobs_set_owner AFTER INSERT ON preview_jobs
BEGIN
    UPDATE preview_jobs SET owner = COALESCE((
        SELECT CASE WHEN s.owner_id IS NOT NULL THEN 'u' || s.owner_id ELSE 's' || s.id END
        FROM nodes n JOIN spaces s ON s.id = n.space_id WHERE n.id = NEW.node_id
    ), '')
    WHERE id = NEW.id;
END;
-- +goose StatementEnd

UPDATE preview_jobs SET owner = COALESCE((
    SELECT CASE WHEN s.owner_id IS NOT NULL THEN 'u' || s.owner_id ELSE 's' || s.id END
    FROM nodes n JOIN spaces s ON s.id = n.space_id WHERE n.id = preview_jobs.node_id
), '');

-- +goose Down
DROP TRIGGER preview_jobs_set_owner;
DROP INDEX preview_jobs_owner;
ALTER TABLE preview_jobs DROP COLUMN owner;
