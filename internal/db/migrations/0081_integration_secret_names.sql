-- The names a secret of an integration may have moved from a closed list in the schema to the
-- provider's own list in Go (a payments provider's API key and webhook secrets, an OAuth
-- provider's client secret): the schema only checks the shape of the name.
--
-- integration_secrets is a leaf table (no table references it), so it is rebuilt: dropping it
-- runs no cascade. Every row, its sealed value and its fingerprint are copied as they are; the
-- name is part of what a value is sealed under, so no name changes.
CREATE TABLE integration_secrets_rebuilt (
    integration_id INTEGER NOT NULL REFERENCES integrations (id) ON DELETE CASCADE,
    name           TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 40 AND name GLOB '[a-z]*' AND name NOT GLOB '*[^a-z0-9_]*'),
    sealed         BLOB NOT NULL,
    set_at         TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    expires_at     TEXT,
    fingerprint    BLOB CHECK (fingerprint IS NULL OR length(fingerprint) = 32),
    PRIMARY KEY (integration_id, name)
) STRICT, WITHOUT ROWID;

INSERT INTO integration_secrets_rebuilt (integration_id, name, sealed, set_at, expires_at, fingerprint)
SELECT integration_id, name, sealed, set_at, expires_at, fingerprint FROM integration_secrets;

DROP TABLE integration_secrets;

ALTER TABLE integration_secrets_rebuilt RENAME TO integration_secrets;

CREATE INDEX integration_secrets_by_fingerprint ON integration_secrets (fingerprint) WHERE fingerprint IS NOT NULL;

CREATE INDEX integration_secrets_unfingerprinted ON integration_secrets (integration_id)
    WHERE fingerprint IS NULL AND name IN ('webhook_secret', 'webhook_secret_previous');

CREATE TRIGGER integration_secrets_fixed
BEFORE UPDATE OF integration_id, name ON integration_secrets
WHEN NEW.integration_id IS NOT OLD.integration_id OR NEW.name IS NOT OLD.name
BEGIN
    SELECT RAISE(ABORT, 'a secret never moves to another integration or changes its name');
END;
