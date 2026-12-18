-- An organization groups workspaces, and its org admins manage the membership of those
-- workspaces. One organization per server at first: the unique index on a constant
-- allows a single row. A workspace belongs to at most one organization. Neither the
-- grouping nor the role grants any access to a space, document, board, app or conversation.
CREATE TABLE organizations (
    id         INTEGER PRIMARY KEY,
    name       TEXT    NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    created_at TEXT    NOT NULL,
    created_by INTEGER REFERENCES users (id) ON DELETE SET NULL
) STRICT;

CREATE UNIQUE INDEX organizations_one_per_server ON organizations ((1));

CREATE TABLE organization_workspaces (
    workspace_id    INTEGER PRIMARY KEY REFERENCES workspaces (id) ON DELETE CASCADE,
    organization_id INTEGER NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    added_at        TEXT    NOT NULL,
    added_by        INTEGER REFERENCES users (id) ON DELETE SET NULL
) STRICT;

CREATE INDEX organization_workspaces_by_organization ON organization_workspaces (organization_id);

CREATE TABLE organization_admins (
    organization_id INTEGER NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    user_id         INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    granted_at      TEXT    NOT NULL,
    granted_by      INTEGER REFERENCES users (id) ON DELETE SET NULL,
    PRIMARY KEY (organization_id, user_id)
) STRICT;

CREATE INDEX organization_admins_by_user ON organization_admins (user_id);
