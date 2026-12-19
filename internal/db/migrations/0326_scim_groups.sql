-- The directory's groups (docs/scim.md): a flat list of named sets of the workspace's directory
-- people, made by the provider's SCIM client. A group grants nothing by itself: only a mapping
-- below does. display_name is unique per workspace, so a provider that looks a group up by name
-- finds one. external_id is the provider's own id for the group, kept only to answer a lookup.
CREATE TABLE scim_groups (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    external_id  TEXT CHECK (external_id IS NULL OR length(external_id) BETWEEN 1 AND 255),
    display_name TEXT NOT NULL CHECK (length(display_name) BETWEEN 1 AND 255),
    created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    UNIQUE (workspace_id, display_name)
) STRICT;

CREATE INDEX scim_groups_by_external_id ON scim_groups (workspace_id, external_id);

CREATE TABLE scim_group_members (
    group_id INTEGER NOT NULL REFERENCES scim_groups (id) ON DELETE CASCADE,
    user_id  INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    PRIMARY KEY (group_id, user_id)
) STRICT, WITHOUT ROWID;

CREATE INDEX scim_group_members_by_user ON scim_group_members (user_id);

-- What a group means for the workspace role of its people. 'member' is the role every person of
-- the directory has already, so only 'admin' grants more.
CREATE TABLE scim_group_roles (
    group_id INTEGER PRIMARY KEY REFERENCES scim_groups (id) ON DELETE CASCADE,
    role     TEXT NOT NULL CHECK (role IN ('admin', 'member'))
) STRICT;

-- What a group means for a shared space. space_generation says which space this was: a removed
-- space's id can be given to another, and such a row grants nothing.
CREATE TABLE scim_group_spaces (
    group_id         INTEGER NOT NULL REFERENCES scim_groups (id) ON DELETE CASCADE,
    space_id         INTEGER NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
    space_generation INTEGER NOT NULL,
    role             TEXT NOT NULL CHECK (role IN ('editor', 'viewer')),
    PRIMARY KEY (group_id, space_id)
) STRICT;

CREATE INDEX scim_group_spaces_by_space ON scim_group_spaces (space_id);

-- A person the sync made an admin. Only a person with a row here is made a member again when the
-- groups stop saying admin: a role an admin set by hand has no row (a hand change deletes it), so it
-- stays.
CREATE TABLE scim_role_grants (
    workspace_id INTEGER NOT NULL,
    user_id      INTEGER NOT NULL,
    PRIMARY KEY (workspace_id, user_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES memberships (workspace_id, user_id) ON DELETE CASCADE
) STRICT;

-- A person whose workspace role an admin set by hand. The groups never change that role again, in
-- either direction. It is a mark of its own and the membership stays `scim`, so the directory still
-- sees the person and can deactivate them: only a `manual` membership leaves the directory.
CREATE TABLE scim_role_holds (
    workspace_id INTEGER NOT NULL,
    user_id      INTEGER NOT NULL,
    PRIMARY KEY (workspace_id, user_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES memberships (workspace_id, user_id) ON DELETE CASCADE
) STRICT;
