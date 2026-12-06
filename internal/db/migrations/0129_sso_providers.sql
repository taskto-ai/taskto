-- Single sign-on providers the server's operator saves on the settings screen. The client
-- secret is sealed with the server's key, bound to the row's id, issuer and client id, and
-- is never stored in the clear. A host that names a providers file keeps authority: its
-- file is used and these rows are left alone. revision is a random value renewed on every
-- save, so a restart can tell which version of a row it loaded.
CREATE TABLE sso_providers (
    id            TEXT    PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 32),
    name          TEXT    NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
    issuer        TEXT    NOT NULL CHECK (length(issuer) BETWEEN 1 AND 512),
    client_id     TEXT    NOT NULL CHECK (length(client_id) BETWEEN 1 AND 512),
    client_secret BLOB    NOT NULL,
    scopes        TEXT    NOT NULL,
    trust_email   INTEGER NOT NULL DEFAULT 0 CHECK (trust_email IN (0, 1)),
    revision      TEXT    NOT NULL CHECK (length(revision) = 32),
    updated_by    INTEGER REFERENCES users (id) ON DELETE SET NULL,
    updated_at    TEXT    NOT NULL
) STRICT;
