-- A workspace may keep its audit events for less time than the server does, never for fewer than
-- 30 days and never for longer: the server's value is the ceiling, and keeping longer is what a
-- legal hold on an audit range is for. A row goes with its workspace. keep_days is NULL once an admin clears the window, so the
-- version keeps counting across a clear and a stale page can't match a later row. updated_by
-- becomes NULL when the account is purged, and nothing else changes then.
CREATE TABLE workspace_audit_retention (
    workspace_id INTEGER PRIMARY KEY REFERENCES workspaces (id) ON DELETE CASCADE,
    keep_days INTEGER CHECK (keep_days IS NULL OR keep_days BETWEEN 30 AND 36500),
    version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_at TEXT NOT NULL CHECK (updated_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    updated_by INTEGER REFERENCES users (id) ON DELETE SET NULL
) STRICT;

CREATE TRIGGER workspace_audit_retention_first_row_only BEFORE INSERT ON workspace_audit_retention
WHEN EXISTS (SELECT 1 FROM workspace_audit_retention WHERE workspace_id = NEW.workspace_id)
BEGIN
    SELECT RAISE(ABORT, 'a workspace''s audit retention is changed in place, never written again as a new row');
END;

CREATE TRIGGER workspace_audit_retention_kept BEFORE DELETE ON workspace_audit_retention
WHEN EXISTS (SELECT 1 FROM workspaces WHERE id = OLD.workspace_id)
BEGIN
    SELECT RAISE(ABORT, 'a workspace''s audit retention goes only with its workspace');
END;

CREATE TRIGGER workspace_audit_retention_only_the_window BEFORE UPDATE ON workspace_audit_retention
WHEN NEW.workspace_id IS NOT OLD.workspace_id
    OR (NEW.version IS NOT OLD.version + 1
        AND NOT (NEW.version IS OLD.version AND NEW.keep_days IS OLD.keep_days AND NEW.updated_at IS OLD.updated_at AND NEW.updated_by IS NULL))
    OR (NEW.version IS OLD.version + 1 AND NEW.updated_by IS NULL AND NEW.keep_days IS NOT NULL)
BEGIN
    SELECT RAISE(ABORT, 'a workspace''s audit retention changes its days and its version, one step at a time, and only a clear has no person');
END;

-- The first cleanup under a window cuts off at the moment the window was confirmed minus its days,
-- so what ages past the cutoff afterwards is not part of what the admin was shown. This row says up
-- to which version of the window a cleanup has run to its end: a window whose version is above it is
-- still in its first cleanup, which a restart before the end resumes with the same bound. Nothing
-- deletes it but the workspace's removal: a cleanup only raises the version, one row per workspace,
-- and an INSERT that would replace the row is refused. No personal data.
CREATE TABLE workspace_audit_retention_passes (
    workspace_id INTEGER PRIMARY KEY REFERENCES workspaces (id) ON DELETE CASCADE,
    finished_version INTEGER NOT NULL CHECK (finished_version >= 1)
) STRICT;

CREATE TRIGGER workspace_audit_retention_passes_window BEFORE INSERT ON workspace_audit_retention_passes
WHEN NOT EXISTS (
    SELECT 1 FROM workspace_audit_retention r WHERE r.workspace_id = NEW.workspace_id AND r.version >= NEW.finished_version
)
BEGIN
    SELECT RAISE(ABORT, 'a cleanup ends a version of a window that its workspace has');
END;

CREATE TRIGGER workspace_audit_retention_passes_first_row_only BEFORE INSERT ON workspace_audit_retention_passes
WHEN EXISTS (SELECT 1 FROM workspace_audit_retention_passes WHERE workspace_id = NEW.workspace_id)
BEGIN
    SELECT RAISE(ABORT, 'a cleanup raises the version of its row in place, never writes it again as a new row');
END;

CREATE TRIGGER workspace_audit_retention_passes_kept BEFORE DELETE ON workspace_audit_retention_passes
WHEN EXISTS (SELECT 1 FROM workspaces WHERE id = OLD.workspace_id)
BEGIN
    SELECT RAISE(ABORT, 'the end of a cleanup is forgotten only with its workspace');
END;

CREATE TRIGGER workspace_audit_retention_passes_only_forward BEFORE UPDATE ON workspace_audit_retention_passes
WHEN NEW.workspace_id IS NOT OLD.workspace_id
    OR NEW.finished_version <= OLD.finished_version
    OR NEW.finished_version > COALESCE((SELECT version FROM workspace_audit_retention WHERE workspace_id = NEW.workspace_id), 0)
BEGIN
    SELECT RAISE(ABORT, 'a cleanup only raises the version it ended, up to the window''s own');
END;
