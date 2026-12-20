-- A shared space may keep its deleted records for less time than the server does, and never for
-- longer: the server's value is the ceiling, and keeping longer is what a legal hold is for. A row
-- names the space by its id and its generation (which no space has twice), so a later space that
-- gets the id back inherits nothing, and it goes with its space. keep_days is NULL once an admin
-- clears the window, so the version keeps counting across a clear and a stale page can't match a
-- later row. updated_by becomes NULL when the account is purged, and nothing else changes then.
-- Only shared spaces have a row.
CREATE TABLE space_retention (
    space_id INTEGER PRIMARY KEY REFERENCES spaces (id) ON DELETE CASCADE,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    space_generation INTEGER NOT NULL,
    keep_days INTEGER CHECK (keep_days IS NULL OR keep_days BETWEEN 1 AND 36500),
    version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_at TEXT NOT NULL CHECK (updated_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    updated_by INTEGER REFERENCES users (id) ON DELETE SET NULL
) STRICT;

CREATE INDEX space_retention_workspace ON space_retention (workspace_id);

CREATE TRIGGER space_retention_shared_space BEFORE INSERT ON space_retention
WHEN NOT EXISTS (
    SELECT 1 FROM spaces
    WHERE id = NEW.space_id AND workspace_id = NEW.workspace_id AND generation = NEW.space_generation AND kind = 'shared'
)
BEGIN
    SELECT RAISE(ABORT, 'a retention window belongs to a shared space of the workspace, at its generation');
END;

CREATE TRIGGER space_retention_first_row_only BEFORE INSERT ON space_retention
WHEN EXISTS (SELECT 1 FROM space_retention WHERE space_id = NEW.space_id)
BEGIN
    SELECT RAISE(ABORT, 'a retention window is changed in place, never written again as a new row');
END;

CREATE TRIGGER space_retention_kept BEFORE DELETE ON space_retention
WHEN EXISTS (SELECT 1 FROM spaces WHERE id = OLD.space_id AND generation = OLD.space_generation)
    AND EXISTS (SELECT 1 FROM workspaces WHERE id = OLD.workspace_id)
BEGIN
    SELECT RAISE(ABORT, 'a retention window goes only with its space or its workspace');
END;

CREATE TRIGGER space_retention_only_the_window BEFORE UPDATE ON space_retention
WHEN NEW.space_id IS NOT OLD.space_id OR NEW.workspace_id IS NOT OLD.workspace_id
    OR NEW.space_generation IS NOT OLD.space_generation
    OR (NEW.version IS NOT OLD.version + 1
        AND NOT (NEW.version IS OLD.version AND NEW.keep_days IS OLD.keep_days AND NEW.updated_at IS OLD.updated_at AND NEW.updated_by IS NULL))
BEGIN
    SELECT RAISE(ABORT, 'a retention window changes its days and its version, one step at a time');
END;
