-- A shared space's retention window is confirmed at a moment (space_retention.updated_at), and the
-- first cleanup under it cuts off at that moment minus the window, so what ages past the cutoff
-- afterwards is not part of what the admin was shown. This row says up to which version of the
-- window a cleanup has run to its end: a window whose version is above it is still in its first
-- cleanup, which a restart before the end resumes with the same bound. The row names the space by
-- its id and its generation and goes with its space, so a later space that gets the id back
-- inherits nothing. Nothing deletes it but the space's removal: a cleanup only raises the
-- version, one row per space, and an INSERT that would replace the row is refused (INSERT OR
-- REPLACE would otherwise delete it without firing the delete trigger). Only shared spaces
-- have one, and none holds a person's data.
CREATE TABLE space_retention_passes (
    space_id INTEGER PRIMARY KEY REFERENCES spaces (id) ON DELETE CASCADE,
    space_generation INTEGER NOT NULL,
    finished_version INTEGER NOT NULL CHECK (finished_version >= 1)
) STRICT;

CREATE TRIGGER space_retention_passes_window BEFORE INSERT ON space_retention_passes
WHEN NOT EXISTS (
    SELECT 1 FROM space_retention r
    WHERE r.space_id = NEW.space_id AND r.space_generation = NEW.space_generation AND r.version >= NEW.finished_version
)
BEGIN
    SELECT RAISE(ABORT, 'a cleanup ends a version of a window that its shared space has, at its generation');
END;

CREATE TRIGGER space_retention_passes_first_row_only BEFORE INSERT ON space_retention_passes
WHEN EXISTS (SELECT 1 FROM space_retention_passes WHERE space_id = NEW.space_id)
BEGIN
    SELECT RAISE(ABORT, 'a cleanup raises the version of its row in place, never writes it again as a new row');
END;

CREATE TRIGGER space_retention_passes_kept BEFORE DELETE ON space_retention_passes
WHEN EXISTS (SELECT 1 FROM spaces WHERE id = OLD.space_id AND generation = OLD.space_generation)
BEGIN
    SELECT RAISE(ABORT, 'the end of a cleanup is forgotten only with its space');
END;

CREATE TRIGGER space_retention_passes_only_forward BEFORE UPDATE ON space_retention_passes
WHEN NEW.space_id IS NOT OLD.space_id OR NEW.space_generation IS NOT OLD.space_generation
    OR NEW.finished_version <= OLD.finished_version
    OR NEW.finished_version > COALESCE((SELECT version FROM space_retention WHERE space_id = NEW.space_id), 0)
BEGIN
    SELECT RAISE(ABORT, 'a cleanup only raises the version it ended, up to the window''s own');
END;

-- A system change of a window, the server's value lowered to it or below, clears the window with
-- no person: updated_by is NULL then, so that the admins of the space's workspace are not shown
-- an operator of another one. A change that sets days still names the person who made it.
DROP TRIGGER space_retention_only_the_window;

CREATE TRIGGER space_retention_only_the_window BEFORE UPDATE ON space_retention
WHEN NEW.space_id IS NOT OLD.space_id OR NEW.workspace_id IS NOT OLD.workspace_id
    OR NEW.space_generation IS NOT OLD.space_generation
    OR (NEW.version IS NOT OLD.version + 1
        AND NOT (NEW.version IS OLD.version AND NEW.keep_days IS OLD.keep_days AND NEW.updated_at IS OLD.updated_at AND NEW.updated_by IS NULL))
    OR (NEW.version IS OLD.version + 1 AND NEW.updated_by IS NULL AND NEW.keep_days IS NOT NULL)
BEGIN
    SELECT RAISE(ABORT, 'a retention window changes its days and its version, one step at a time, and only a clear has no person');
END;
