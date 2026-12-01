-- The reminder catch-up is one periodic job of the server (internal/apps), not one job per
-- person and workspace. A person's jobs end when they leave a workspace, so the last live
-- catch-up of a person could be removed while a wait in another workspace they still belong
-- to stayed, and a catch-up that had used its tries was not started again when a slot freed.
-- The sweep stays, as the re-sync and the account purge do. Rows of the old per-person jobs
-- are removed; the server queues the sweep when it starts, and whenever a wait is recorded.

DELETE FROM scheduled_jobs WHERE kind = 'app.reminder-catch-up';

DROP TRIGGER memberships_drop_jobs;
CREATE TRIGGER memberships_drop_jobs
AFTER DELETE ON memberships
BEGIN
    DELETE FROM scheduled_jobs
    WHERE user_id = OLD.user_id AND workspace_id = OLD.workspace_id
      AND kind NOT IN ('account.purge', 'app.reminder-resync', 'app.reminder-catch-up');
END;

DROP TRIGGER users_hand_over_reminder_resync;
CREATE TRIGGER users_hand_over_server_reminder_jobs
BEFORE DELETE ON users
BEGIN
    UPDATE OR IGNORE scheduled_jobs
    SET user_id = (SELECT min(id) FROM users WHERE id <> OLD.id)
    WHERE user_id = OLD.id AND kind IN ('app.reminder-resync', 'app.reminder-catch-up')
      AND EXISTS (SELECT 1 FROM users WHERE id <> OLD.id);
END;

-- The sweep's workspace is only where its row is kept. Removing that workspace hands the
-- row to another one, in the same transaction, so waits elsewhere do not wait for a restart.
CREATE TRIGGER workspaces_hand_over_reminder_catch_up
BEFORE DELETE ON workspaces
BEGIN
    UPDATE OR IGNORE scheduled_jobs
    SET workspace_id = (SELECT min(id) FROM workspaces WHERE id <> OLD.id)
    WHERE workspace_id = OLD.id AND kind = 'app.reminder-catch-up'
      AND EXISTS (SELECT 1 FROM workspaces WHERE id <> OLD.id);
END;
