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
