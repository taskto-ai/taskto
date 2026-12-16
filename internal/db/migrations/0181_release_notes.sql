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
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    version TEXT NOT NULL REFERENCES installed_releases(version) ON DELETE CASCADE,
    PRIMARY KEY (user_id, workspace_id, version)
) STRICT;

CREATE TRIGGER memberships_drop_release_dismissals AFTER DELETE ON memberships
BEGIN
    DELETE FROM dismissed_releases WHERE user_id = OLD.user_id AND workspace_id = OLD.workspace_id;
END;
