-- How many times each member reached a cloud file source (Google Drive, OneDrive and SharePoint), per day,
-- by what they did: listed a folder, searched, read a file or sent one to a chat. The name is the source's
-- provider, from a closed list, never an integration's name, a file, a reference or a query. A CHECK can't
-- be altered, so the table is rebuilt with the rows it has.
CREATE TABLE agent_activity_daily_v4 (
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    day TEXT NOT NULL CHECK (length(day) = 10),
    kind TEXT NOT NULL CHECK (kind IN ('tool', 'denial', 'approval_asked', 'approval_allowed', 'approval_denied', 'approval_expired', 'approval_unavailable', 'approval_busy',
        'file_list', 'file_search', 'file_read', 'file_send')),
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
    count INTEGER NOT NULL CHECK (count >= 1),
    PRIMARY KEY (user_id, workspace_id, day, kind, name),
    CHECK (kind NOT LIKE 'approval\_%' ESCAPE '\' OR name IN ('write', 'destructive', 'external', 'browser', 'computer')),
    CHECK (kind NOT LIKE 'file\_%' ESCAPE '\' OR name IN ('google_drive', 'microsoft_files'))
) STRICT, WITHOUT ROWID;

INSERT INTO agent_activity_daily_v4 (user_id, workspace_id, day, kind, name, count)
SELECT user_id, workspace_id, day, kind, name, count FROM agent_activity_daily;

DROP TABLE agent_activity_daily;

ALTER TABLE agent_activity_daily_v4 RENAME TO agent_activity_daily;

CREATE INDEX agent_activity_daily_workspace ON agent_activity_daily (workspace_id, day);
CREATE INDEX agent_activity_daily_day ON agent_activity_daily (day);
