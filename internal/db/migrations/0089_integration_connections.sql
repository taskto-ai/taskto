-- Per-person connections to an OAuth integration (docs/integrations.md): the admin registers the
-- workspace's OAuth client once, and each person connects their own account to it, so what
-- taskto reaches through a connection is what that account may see. A connection belongs to one
-- person and nobody else, admins included, reads or uses it.
--
-- A person's tokens are sealed with the server key (internal/serverkey) under associated data
-- that names the workspace, the integration (its row id and public id), the person, the
-- connection and what is sealed, so a value copied to another connection's row, person,
-- integration or workspace doesn't open. Nothing reads them back to a person.

CREATE TABLE integration_connections (
    -- AUTOINCREMENT, so an id is never given to a second connection: the sealed tokens are bound to it.
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    integration_id INTEGER NOT NULL REFERENCES integrations (id) ON DELETE CASCADE,
    user_id        INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- The provider's stable id of the account, and the label the person reads (usually an email).
    subject        TEXT NOT NULL CHECK (length(subject) BETWEEN 1 AND 255),
    label          TEXT NOT NULL DEFAULT '' CHECK (length(label) <= 320),
    scopes         TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(scopes) AND json_type(scopes) = 'array'),
    -- refresh_failed: the provider refused the refresh token; the person connects again.
    state          TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'refresh_failed')),
    created_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    UNIQUE (integration_id, user_id)
) STRICT;

CREATE INDEX integration_connections_by_user ON integration_connections (user_id, id);

-- One sealed JSON value: the access token, the refresh token and the token type. expires_at is
-- when the access token ends, kept apart so that a refresh is decided without opening it.
CREATE TABLE integration_connection_tokens (
    connection_id INTEGER PRIMARY KEY REFERENCES integration_connections (id) ON DELETE CASCADE,
    sealed        BLOB NOT NULL,
    expires_at    TEXT
) STRICT;

-- Leaving a workspace ends the person's connections in it, in the transaction that ends the
-- membership, whatever code ends it.
CREATE TRIGGER memberships_drop_connections
AFTER DELETE ON memberships
BEGIN
    DELETE FROM integration_connections
    WHERE user_id = OLD.user_id
      AND integration_id IN (SELECT id FROM integrations WHERE workspace_id = OLD.workspace_id);
END;
