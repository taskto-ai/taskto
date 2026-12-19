-- The organization's defaults for the workspaces it groups. No row means no defaults. A
-- default is a ceiling and never a grant: where it and the server's own setting differ, the
-- stricter one applies (a smaller non-zero storage quota, 0 meaning unlimited and so the least
-- strict; the more restrictive of the workspace creation modes, 'anyone' being the least
-- strict). Workspaces outside the organization are not affected.
CREATE TABLE organization_defaults (
    organization_id         INTEGER PRIMARY KEY REFERENCES organizations (id) ON DELETE CASCADE,
    storage_quota_workspace INTEGER NOT NULL DEFAULT 0 CHECK (storage_quota_workspace BETWEEN 0 AND 9007199254740991),
    storage_quota_user      INTEGER NOT NULL DEFAULT 0 CHECK (storage_quota_user BETWEEN 0 AND 9007199254740991),
    workspace_creation      TEXT    NOT NULL DEFAULT 'anyone' CHECK (workspace_creation IN ('anyone', 'admins', 'off')),
    updated_at              TEXT    NOT NULL,
    updated_by              INTEGER REFERENCES users (id) ON DELETE SET NULL
) STRICT;
