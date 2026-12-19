-- The monthly cap alerts already sent: one row per person, UTC month and threshold (a
-- percentage of the cap), so each is sent once a month. Rows older than the usage retention
-- are removed as new ones are written.
CREATE TABLE usage_budget_alerts (
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    month TEXT NOT NULL CHECK (length(month) = 7),
    threshold INTEGER NOT NULL CHECK (threshold IN (80, 100)),
    PRIMARY KEY (workspace_id, user_id, month, threshold)
) STRICT, WITHOUT ROWID;
