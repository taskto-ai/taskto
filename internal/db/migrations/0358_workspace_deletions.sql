-- The server operator's request to delete a whole workspace. While a request is pending (state requested
-- or purging) the workspace is suspended: its members are refused in it, its access tokens stop working,
-- and its agents, routines and scheduled jobs are held, until the request is cancelled or purged. The row
-- names the workspace by its id and creation time (which no workspace has twice, so a later workspace
-- that gets the id back inherits nothing) and is not a foreign key on purpose: the ledger outlives the
-- workspace it names. A request goes from requested to cancelled, or from requested to purging and then
-- purged; purging is the purge's own claim, which is stamped at or after purge_after and which a cancel
-- can no longer undo. A cancelled or purged request is final; only requested_by and cancelled_by may
-- change afterwards, to NULL when the account is purged. Ids are never given twice (AUTOINCREMENT), and
-- an INSERT that names the id of a row, or that repeats a pending request, is refused, since INSERT OR
-- REPLACE would otherwise delete that row without firing the delete trigger. The setup workspace is never
-- named by a row, and a row is only written for a workspace that exists with that creation time. The view
-- suspended_workspaces is the one definition of "suspended": a pending row whose creation time is the
-- creation time of the workspace that has the id now, so a row left behind for a workspace that is gone
-- suspends none that later gets its id.
CREATE TABLE workspace_deletions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL,
    workspace_created_at TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'requested' CHECK (state IN ('requested', 'purging', 'cancelled', 'purged')),
    requested_by INTEGER REFERENCES users (id) ON DELETE SET NULL,
    requested_at TEXT NOT NULL CHECK (requested_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    purge_after TEXT NOT NULL CHECK (purge_after GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    cancelled_at TEXT CHECK (cancelled_at IS NULL OR cancelled_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    cancelled_by INTEGER REFERENCES users (id) ON DELETE SET NULL,
    purge_started_at TEXT CHECK (purge_started_at IS NULL OR purge_started_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    purged_at TEXT CHECK (purged_at IS NULL OR purged_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    CHECK (purge_after > requested_at),
    CHECK ((state = 'cancelled') = (cancelled_at IS NOT NULL)),
    CHECK (cancelled_by IS NULL OR cancelled_at IS NOT NULL),
    CHECK ((state IN ('purging', 'purged')) = (purge_started_at IS NOT NULL)),
    CHECK ((state = 'purged') = (purged_at IS NOT NULL)),
    CHECK (purged_at IS NULL OR purged_at >= purge_started_at)
) STRICT;

CREATE VIEW suspended_workspaces AS
SELECT wd.workspace_id AS id
FROM workspace_deletions wd
JOIN workspaces w ON w.id = wd.workspace_id AND w.created_at = wd.workspace_created_at
WHERE wd.state IN ('requested', 'purging');

CREATE INDEX workspace_deletions_workspace ON workspace_deletions (workspace_id, id);
CREATE UNIQUE INDEX workspace_deletions_one_pending ON workspace_deletions (workspace_id) WHERE state IN ('requested', 'purging');
CREATE INDEX workspace_deletions_due ON workspace_deletions (purge_after) WHERE state = 'requested';

CREATE TRIGGER workspace_deletions_new_id BEFORE INSERT ON workspace_deletions
WHEN NEW.id IS NOT NULL AND EXISTS (SELECT 1 FROM workspace_deletions WHERE id = NEW.id)
BEGIN
    SELECT RAISE(ABORT, 'a workspace deletion is never replaced');
END;

CREATE TRIGGER workspace_deletions_not_replaced BEFORE INSERT ON workspace_deletions
WHEN NEW.state = 'requested'
    AND EXISTS (SELECT 1 FROM workspace_deletions WHERE workspace_id = NEW.workspace_id AND state IN ('requested', 'purging'))
BEGIN
    SELECT RAISE(ABORT, 'a pending workspace deletion is never replaced');
END;

CREATE TRIGGER workspace_deletions_requested_first BEFORE INSERT ON workspace_deletions
WHEN NEW.state <> 'requested'
BEGIN
    SELECT RAISE(ABORT, 'a workspace deletion is requested first, then cancelled or purged');
END;

CREATE TRIGGER workspace_deletions_a_workspace_that_exists BEFORE INSERT ON workspace_deletions
WHEN NOT EXISTS (SELECT 1 FROM workspaces WHERE id = NEW.workspace_id AND created_at = NEW.workspace_created_at AND is_setup = 0)
BEGIN
    SELECT RAISE(ABORT, 'a workspace deletion names a workspace that exists, at its creation time, and is not the setup workspace');
END;

CREATE TRIGGER workspace_deletions_ledger_kept BEFORE DELETE ON workspace_deletions
WHEN EXISTS (SELECT 1 FROM workspaces WHERE id = OLD.workspace_id AND created_at = OLD.workspace_created_at)
BEGIN
    SELECT RAISE(ABORT, 'a workspace deletion is never deleted while its workspace exists, only cancelled or purged');
END;

CREATE TRIGGER workspace_deletions_only_forward BEFORE UPDATE ON workspace_deletions
WHEN NEW.id IS NOT OLD.id OR NEW.workspace_id IS NOT OLD.workspace_id OR NEW.workspace_created_at IS NOT OLD.workspace_created_at
    OR NEW.requested_at IS NOT OLD.requested_at OR NEW.purge_after IS NOT OLD.purge_after
    OR (NEW.requested_by IS NOT OLD.requested_by AND NEW.requested_by IS NOT NULL)
    OR (NEW.cancelled_by IS NOT OLD.cancelled_by AND NEW.cancelled_by IS NOT NULL AND OLD.cancelled_at IS NOT NULL)
    OR (OLD.state IN ('cancelled', 'purged') AND (NEW.state IS NOT OLD.state OR NEW.cancelled_at IS NOT OLD.cancelled_at
        OR NEW.purge_started_at IS NOT OLD.purge_started_at OR NEW.purged_at IS NOT OLD.purged_at))
    OR (OLD.state = 'requested' AND NEW.state NOT IN ('requested', 'cancelled', 'purging'))
    OR (OLD.state = 'purging' AND (NEW.state NOT IN ('purging', 'purged') OR NEW.purge_started_at IS NOT OLD.purge_started_at))
BEGIN
    SELECT RAISE(ABORT, 'a workspace deletion goes from requested to cancelled, or to purging and then purged, once');
END;

CREATE TRIGGER workspace_deletions_not_before_purge_after BEFORE UPDATE ON workspace_deletions
WHEN NEW.state IN ('purging', 'purged') AND NEW.purge_started_at < OLD.purge_after
BEGIN
    SELECT RAISE(ABORT, 'a workspace is not purged before its purge_after');
END;
