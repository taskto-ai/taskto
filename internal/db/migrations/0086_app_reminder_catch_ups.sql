-- The apps whose reminders found a person at the scheduler's limit and still wait for a free
-- place (internal/apps, the reminders' catch-up): one row for a person, a workspace and an app,
-- the person being the creator of the records that wait. This table is all that a catch-up
-- knows of what is owed: every pass reads it again inside each write transaction, syncs one
-- app and removes that app's row in the same transaction when nothing of it still waits, so a
-- row written while a pass runs is never removed by it. The catch-up job places them, but a
-- person's server jobs have a bound of their own and a job that can't be queued must not lose
-- the wait, so any live catch-up job of the same person serves a workspace that has none of
-- its own. A row goes with the person, the workspace or the app.
CREATE TABLE app_reminder_catch_ups (
    user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    app_id       INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, workspace_id, app_id)
) STRICT, WITHOUT ROWID;

-- Leaving a workspace ends the wait in it, as it ends the person's jobs there (migration 0038).
CREATE TRIGGER memberships_drop_reminder_catch_ups
AFTER DELETE ON memberships
BEGIN
    DELETE FROM app_reminder_catch_ups WHERE user_id = OLD.user_id AND workspace_id = OLD.workspace_id;
END;
