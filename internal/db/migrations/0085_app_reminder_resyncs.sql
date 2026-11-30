-- A request to place an app's reminders again: either for one app (its grants changed) or for
-- one person in a workspace (their account was enabled). It is written in the transaction of the
-- change, so it exists exactly when the change does; a job of the scheduler does the work after the
-- commit, in batches, and the cursor says where the last batch stopped so a restart resumes there.
-- A new request for the same app or person starts the walk again from the beginning. A request
-- goes with its app, its person or its workspace; the work is derived from what is stored when it
-- runs, so a request that outlives a change does nothing wrong.
CREATE TABLE app_reminder_resyncs (
    id           INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    app_id       INTEGER REFERENCES apps (id) ON DELETE CASCADE,
    user_id      INTEGER REFERENCES users (id) ON DELETE CASCADE,
    app_after    INTEGER NOT NULL DEFAULT 0,
    row_after    INTEGER NOT NULL DEFAULT 0,
    CHECK ((app_id IS NULL) <> (user_id IS NULL))
) STRICT;

CREATE UNIQUE INDEX app_reminder_resyncs_by_app ON app_reminder_resyncs (app_id) WHERE app_id IS NOT NULL;
CREATE UNIQUE INDEX app_reminder_resyncs_by_user ON app_reminder_resyncs (workspace_id, user_id) WHERE user_id IS NOT NULL;
CREATE INDEX app_reminder_resyncs_by_workspace ON app_reminder_resyncs (workspace_id, id);

-- The job that does this work is the server's, and doesn't depend on the person who asked for it:
-- a job that goes when that person leaves the workspace (the trigger of migration 0050) would strand
-- the requests above until another change in the workspace queued a new one. Those jobs stay, as the
-- purge of an account does.
DROP TRIGGER memberships_drop_jobs;
CREATE TRIGGER memberships_drop_jobs
AFTER DELETE ON memberships
BEGIN
    DELETE FROM scheduled_jobs
    WHERE user_id = OLD.user_id AND workspace_id = OLD.workspace_id AND kind NOT IN ('account.purge', 'app.reminder-resync');
END;
