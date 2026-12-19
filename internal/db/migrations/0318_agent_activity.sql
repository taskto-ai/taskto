-- Counts of what each member's agents did, per day: the calls of each tool and the refusals of
-- each policy rule. A row is a name and a number and nothing else: never a conversation, a
-- title, an argument or a reply. kind is 'tool' (name is a registered tool's name) or 'denial'
-- (name is a policy rule's reason). Rows are kept 400 days, like agent_usage_daily, and go with
-- the person or the workspace.
CREATE TABLE agent_activity_daily (
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    day TEXT NOT NULL CHECK (length(day) = 10),
    kind TEXT NOT NULL CHECK (kind IN ('tool', 'denial')),
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
    count INTEGER NOT NULL CHECK (count >= 1),
    PRIMARY KEY (user_id, workspace_id, day, kind, name)
) STRICT, WITHOUT ROWID;

CREATE INDEX agent_activity_daily_workspace ON agent_activity_daily (workspace_id, day);
CREATE INDEX agent_activity_daily_day ON agent_activity_daily (day);
