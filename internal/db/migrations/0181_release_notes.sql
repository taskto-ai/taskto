CREATE TABLE installed_releases (
    id INTEGER PRIMARY KEY,
    version TEXT NOT NULL UNIQUE
) STRICT;

CREATE TABLE installed_release_texts (
    version TEXT NOT NULL REFERENCES installed_releases(version) ON DELETE CASCADE,
    language TEXT NOT NULL,
    highlights TEXT NOT NULL,
    PRIMARY KEY (version, language)
) STRICT;

CREATE TABLE dismissed_releases (
    user_id INTEGER NOT NULL,
    workspace_id INTEGER NOT NULL,
    version TEXT NOT NULL REFERENCES installed_releases(version) ON DELETE CASCADE,
    PRIMARY KEY (user_id, workspace_id, version),
    FOREIGN KEY (workspace_id, user_id) REFERENCES memberships(workspace_id, user_id) ON DELETE CASCADE
) STRICT;
