-- The built-in agent's tool approvals (internal/toolapproval) are counted beside the tools and the
-- refusals, by the tool's class and never by an argument, a tool's text or a conversation: kind
-- 'approval_asked', 'approval_allowed', 'approval_denied', 'approval_expired' and
-- 'approval_unavailable' (refused because nobody was there to answer), whose name is one of the
-- classes an admin can make mandatory. A CHECK can't be altered, so the table is rebuilt with the
-- rows it has.
CREATE TABLE agent_activity_daily_v2 (
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    day TEXT NOT NULL CHECK (length(day) = 10),
    kind TEXT NOT NULL CHECK (kind IN ('tool', 'denial', 'approval_asked', 'approval_allowed', 'approval_denied', 'approval_expired', 'approval_unavailable')),
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
    count INTEGER NOT NULL CHECK (count >= 1),
    PRIMARY KEY (user_id, workspace_id, day, kind, name),
    CHECK (kind NOT LIKE 'approval\_%' ESCAPE '\' OR name IN ('write', 'destructive', 'external', 'browser', 'computer'))
) STRICT, WITHOUT ROWID;

INSERT INTO agent_activity_daily_v2 (user_id, workspace_id, day, kind, name, count)
SELECT user_id, workspace_id, day, kind, name, count FROM agent_activity_daily;

DROP TABLE agent_activity_daily;

ALTER TABLE agent_activity_daily_v2 RENAME TO agent_activity_daily;

CREATE INDEX agent_activity_daily_workspace ON agent_activity_daily (workspace_id, day);
CREATE INDEX agent_activity_daily_day ON agent_activity_daily (day);
