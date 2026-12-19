-- Which feed made a directory row (docs/directory-sync.md): 'scim' for a person a SCIM token
-- manages and 'directory' for one the pull of the workspace's Google directory manages. Both
-- bind the account to the same issuer when Google is the sign-in provider, so the issuer can't
-- tell them apart; the source can. Each feed lists, changes and removes only the rows of its own
-- source, so a pull never removes a person SCIM provisioned and a SCIM token never changes one
-- the pull manages.
ALTER TABLE scim_users ADD COLUMN source TEXT NOT NULL DEFAULT 'scim' CHECK (source IN ('scim', 'directory'));

-- A directory connection's pull belongs to the workspace, not to the admin who connected it, so
-- leaving the workspace doesn't end it: the job of 'directory.sync' stays with the account it was
-- armed for, which the pull never asks for access (a server job), and the reconciliation the
-- server runs re-arms it for another admin when that account is gone.
DROP TRIGGER memberships_drop_jobs;
CREATE TRIGGER memberships_drop_jobs AFTER DELETE ON memberships
BEGIN
    DELETE FROM scheduled_jobs WHERE user_id = OLD.user_id AND workspace_id = OLD.workspace_id
        AND kind NOT IN ('account.purge', 'app.reminder-resync', 'app.reminder-catch-up', 'conversation.children', 'node.job-check', 'directory.sync');
    UPDATE conversation_children SET state = 'stopping'
        WHERE owner_id = OLD.user_id AND workspace_id = OLD.workspace_id AND state IN ('queued','starting','running');
END;
