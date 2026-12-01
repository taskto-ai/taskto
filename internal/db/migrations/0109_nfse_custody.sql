-- Both values are replaced in one statement and bound to the integration identity.
CREATE TABLE integration_nfse_custody (
    integration_id INTEGER PRIMARY KEY REFERENCES integrations (id) ON DELETE CASCADE,
    bundle BLOB NOT NULL,
    password BLOB NOT NULL
) STRICT;
