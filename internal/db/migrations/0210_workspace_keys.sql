CREATE TABLE workspace_keys (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 40),
    endpoint TEXT NOT NULL,
    tool TEXT NOT NULL,
    header TEXT NOT NULL,
    source TEXT NOT NULL,
    sealed BLOB NOT NULL,
    version INTEGER NOT NULL DEFAULT 1,
    UNIQUE(workspace_id, id),
    UNIQUE(workspace_id, name)
) STRICT;

CREATE TABLE workspace_key_users (
    workspace_id INTEGER NOT NULL,
    key_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL,
    PRIMARY KEY (workspace_id, key_id, user_id),
    FOREIGN KEY (workspace_id, key_id) REFERENCES workspace_keys(workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, user_id) REFERENCES memberships(workspace_id, user_id) ON DELETE CASCADE
) STRICT;

CREATE INDEX workspace_key_users_member ON workspace_key_users(workspace_id, user_id);

CREATE TRIGGER workspace_key_access_removed AFTER DELETE ON workspace_key_users
BEGIN
    UPDATE workspace_keys SET version = version + 1 WHERE id = OLD.key_id;
END;
