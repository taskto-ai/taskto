-- What the purge of a deleted workspace is waiting for (docs/data-retention.md): a closed reason that the
-- operator's read of the deletion shows, set by each pass of the purge job and cleared when a pass goes
-- on, and the time of that pass. purge_blocked is NULL while nothing holds the purge back. Only a pending
-- request has either (a cancelled or purged one keeps the last value it had, and nothing writes it again).
ALTER TABLE workspace_deletions ADD COLUMN purge_blocked TEXT CHECK (purge_blocked IS NULL OR purge_blocked IN
    ('legal_hold', 'no_backup_schedule', 'backup_pending', 'backup_unreadable', 'files_not_removed', 'cleanups_pending', 'setup_workspace', 'purge_failed'));
ALTER TABLE workspace_deletions ADD COLUMN purge_checked_at TEXT CHECK (purge_checked_at IS NULL OR purge_checked_at GLOB
    '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z');

-- The purge of a workspace belongs to the server, not to the account its job was armed for, so leaving the
-- workspace doesn't end it (the purge removes every membership itself, and each removal would otherwise
-- delete its own job): the reconciliation the server runs arms it again for another operator when the
-- account is gone.
DROP TRIGGER memberships_drop_jobs;
CREATE TRIGGER memberships_drop_jobs AFTER DELETE ON memberships
BEGIN
    DELETE FROM scheduled_jobs WHERE user_id = OLD.user_id AND workspace_id = OLD.workspace_id
        AND kind NOT IN ('account.purge', 'app.reminder-resync', 'app.reminder-catch-up', 'conversation.children', 'node.job-check', 'directory.sync', 'space.purge', 'workspace.purge');
    UPDATE conversation_children SET state = 'stopping'
        WHERE owner_id = OLD.user_id AND workspace_id = OLD.workspace_id AND state IN ('queued','starting','running');
END;
