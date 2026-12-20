-- What the purge of a deleted shared space is waiting for (docs/data-retention.md): a closed reason that
-- the admins' read of the deletion shows, set by each pass of the purge job and cleared when a pass
-- goes on, and the time of that pass. purge_blocked is NULL while nothing holds the purge back.
ALTER TABLE space_deletions ADD COLUMN purge_blocked TEXT CHECK (purge_blocked IS NULL OR purge_blocked IN
    ('legal_hold', 'no_backup_schedule', 'backup_pending', 'backup_unreadable', 'files_not_removed'));
ALTER TABLE space_deletions ADD COLUMN purge_checked_at TEXT CHECK (purge_checked_at IS NULL OR purge_checked_at GLOB
    '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z');

-- A purge belongs to the workspace, not to the admin the job was armed for, so leaving the workspace
-- doesn't end it: the job of 'space.purge' stays with the account it was armed for, which it never
-- asks for access (a server job), and the reconciliation the server runs re-arms it for another admin
-- when that account is gone.
DROP TRIGGER memberships_drop_jobs;
CREATE TRIGGER memberships_drop_jobs AFTER DELETE ON memberships
BEGIN
    DELETE FROM scheduled_jobs WHERE user_id = OLD.user_id AND workspace_id = OLD.workspace_id
        AND kind NOT IN ('account.purge', 'app.reminder-resync', 'app.reminder-catch-up', 'conversation.children', 'node.job-check', 'directory.sync', 'space.purge');
    UPDATE conversation_children SET state = 'stopping'
        WHERE owner_id = OLD.user_id AND workspace_id = OLD.workspace_id AND state IN ('queued','starting','running');
END;
