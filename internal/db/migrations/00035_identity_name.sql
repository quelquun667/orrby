-- +goose Up
-- The name the provider gave the identity when it was linked (its
-- preferred username, else its e-mail): a plain, bounded text shown in the
-- account page and the journal, never an identifier. NULL for an identity
-- linked before this column, or one that gave no usable name.
ALTER TABLE user_identities ADD COLUMN name TEXT CHECK (name IS NULL OR length(name) BETWEEN 1 AND 128);

-- +goose Down
ALTER TABLE user_identities DROP COLUMN name;
