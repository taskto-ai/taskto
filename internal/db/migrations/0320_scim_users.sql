-- The directory's user resource (docs/scim.md): a person a workspace's SCIM token manages. The row
-- is kept when the directory deactivates the person (their membership of the workspace is gone, the
-- resource is not), so the provider can read and reactivate them by the same id, and dropped by a
-- DELETE. issuer and external_id are the identity the account is bound to in user_identities
-- (the provider's issuer and the externalId it sends as the subject).
CREATE TABLE scim_users (
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    issuer       TEXT NOT NULL CHECK (length(issuer) BETWEEN 1 AND 512),
    external_id  TEXT NOT NULL CHECK (length(external_id) BETWEEN 1 AND 255),
    created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (workspace_id, user_id)
) STRICT;

CREATE INDEX scim_users_by_user ON scim_users (user_id);

-- Who did an audit event: 'user' (actor_id says which, or nothing for an anonymous attempt) or
-- 'provisioning', the directory sync of docs/scim.md, which is no person and has no actor_id.
ALTER TABLE audit_events ADD COLUMN actor_kind TEXT NOT NULL DEFAULT 'user' CHECK (actor_kind IN ('user', 'provisioning'));
