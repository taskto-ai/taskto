-- The people whose reminders of a workspace's apps found them at the scheduler's limit and still
-- wait for a free place (internal/apps, the reminders' catch-up): one row for a person and a
-- workspace. The catch-up job is what places them, but a person's server jobs have a bound of
-- their own and a job that can't be queued must not lose the wait, so the wait is kept here, and
-- any live catch-up job of the same person serves a workspace that has none of its own. The row
-- goes when a run finds nothing left to place, and with the person or the workspace.
CREATE TABLE app_reminder_catch_ups (
    user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, workspace_id)
) STRICT, WITHOUT ROWID;

-- Leaving a workspace ends the wait in it, as it ends the person's jobs there (migration 0038).
CREATE TRIGGER memberships_drop_reminder_catch_ups
AFTER DELETE ON memberships
BEGIN
    DELETE FROM app_reminder_catch_ups WHERE user_id = OLD.user_id AND workspace_id = OLD.workspace_id;
END;
