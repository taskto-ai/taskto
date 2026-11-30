-- A request to place an app's reminders again: either for one app (its grants changed) or for
-- one person in a workspace (their account was enabled). It is written in the transaction of the
-- change, so it exists exactly when the change does; one job of the scheduler for the whole
-- server does the work after the commit, in batches, and the cursor says where the last batch
-- stopped so a restart resumes there. A new request for the same app or person starts the walk
-- again from the beginning. requested_ms is when the last change was made (the latest of the
-- requests merged into this one): a reminder that fell due after it, and after the record's own last
-- edit, and before the work ran is still owed, as it was when the change placed its reminders
-- itself; one that fell due before a change that made it eligible never was. A request goes with its app, its person or
-- its workspace; the work is derived from what is stored when it runs, so a request that outlives a
-- change does nothing wrong. A request whose work fails is counted (failures) and, after a few
-- tries, set aside, so one request that cannot be done never uses up the retries of the shared job
-- and leaves the requests of other workspaces waiting.
CREATE TABLE app_reminder_resyncs (
    id           INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    app_id       INTEGER REFERENCES apps (id) ON DELETE CASCADE,
    user_id      INTEGER REFERENCES users (id) ON DELETE CASCADE,
    app_after    INTEGER NOT NULL DEFAULT 0,
    row_after    INTEGER NOT NULL DEFAULT 0,
    failures     INTEGER NOT NULL DEFAULT 0,
    requested_ms INTEGER NOT NULL,
    CHECK ((app_id IS NULL) <> (user_id IS NULL))
) STRICT;

CREATE UNIQUE INDEX app_reminder_resyncs_by_app ON app_reminder_resyncs (app_id) WHERE app_id IS NOT NULL;
CREATE UNIQUE INDEX app_reminder_resyncs_by_user ON app_reminder_resyncs (workspace_id, user_id) WHERE user_id IS NOT NULL;

-- The job that does this work is the server's, and doesn't depend on the person who asked for it:
-- it is one row, owned by the account with the lowest id, whoever asked. A job that goes when its
-- owner leaves a workspace (the trigger of migration 0050) would strand the requests above until
-- another change queued a new one, so those jobs stay, as the purge of an account does.
DROP TRIGGER memberships_drop_jobs;
CREATE TRIGGER memberships_drop_jobs
AFTER DELETE ON memberships
BEGIN
    DELETE FROM scheduled_jobs
    WHERE user_id = OLD.user_id AND workspace_id = OLD.workspace_id AND kind NOT IN ('account.purge', 'app.reminder-resync');
END;

-- When the owner's account is removed, the job passes to the account that has the lowest id then,
-- in the transaction of the removal, so the requests of other people never wait for a restart.
CREATE TRIGGER users_hand_over_reminder_resync
BEFORE DELETE ON users
BEGIN
    UPDATE OR IGNORE scheduled_jobs
    SET user_id = (SELECT min(id) FROM users WHERE id <> OLD.id)
    WHERE user_id = OLD.id AND kind = 'app.reminder-resync' AND EXISTS (SELECT 1 FROM users WHERE id <> OLD.id);
END;
