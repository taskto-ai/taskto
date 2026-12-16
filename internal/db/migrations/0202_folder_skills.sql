CREATE TABLE folder_skills (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    space_id INTEGER NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
    generation INTEGER NOT NULL,
    folder TEXT NOT NULL,
    path TEXT NOT NULL,
    name TEXT NOT NULL,
    digest TEXT NOT NULL,
    UNIQUE (workspace_id, user_id, space_id, generation, path),
    UNIQUE (workspace_id, user_id, space_id, generation, folder, name)
) STRICT;
CREATE TRIGGER folder_skills_leave AFTER DELETE ON memberships BEGIN
    DELETE FROM folder_skills WHERE workspace_id = OLD.workspace_id AND user_id = OLD.user_id;
END;
CREATE TRIGGER folder_skills_leave_space AFTER DELETE ON space_members BEGIN
    DELETE FROM folder_skills WHERE space_id = OLD.space_id AND user_id = OLD.user_id;
END;

-- Keep a chat private even after its original space is removed.
CREATE TABLE skill_folders (
    conversation_id INTEGER PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
    space_id INTEGER NOT NULL,
    generation INTEGER NOT NULL,
    folder TEXT NOT NULL
) STRICT;
