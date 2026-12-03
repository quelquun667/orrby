-- Secrets (S3 keys, OIDC client secrets, LDAP passwords), encrypted with the
-- key in <data dir>/secret.key by internal/secrets. value is the sealed
-- payload (format version, nonce, ciphertext), never the plain text. Names
-- starting with "_" are reserved for the store itself (_key_check).

-- +goose Up
CREATE TABLE secrets (
    name       TEXT    PRIMARY KEY CHECK (name <> ''),
    value      BLOB    NOT NULL,
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
) WITHOUT ROWID;

-- +goose Down
DROP TABLE secrets;
