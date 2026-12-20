-- When the owner answered a question, so that a refused call is not asked again at once: a call the owner
-- denied is refused for a short while (internal/toolapproval, DenyHold) instead of being a new question.
-- The time lies within the question's own life. The time a hold first refused the denied call is kept once,
-- so that the owner's one decision is counted once however often the call is repeated.
ALTER TABLE agent_tool_approvals ADD COLUMN answered_at INTEGER
    CHECK (answered_at IS NULL OR (answered_at >= created_at AND answered_at <= expires_at));
ALTER TABLE agent_tool_approvals ADD COLUMN held_at INTEGER
    CHECK (held_at IS NULL OR (answered_at IS NOT NULL AND held_at >= answered_at));

DROP TRIGGER agent_tool_approvals_insert;

-- A question is a new pending row, with no answer yet, of a conversation its owner can still use tools in, and takes no other row's place.
CREATE TRIGGER agent_tool_approvals_insert BEFORE INSERT ON agent_tool_approvals
WHEN NEW.state IS NOT 'pending'
    OR NEW.answered_at IS NOT NULL
    OR NEW.held_at IS NOT NULL
    OR NOT EXISTS (SELECT 1 FROM conversations c
        WHERE c.id = NEW.conversation_id AND c.workspace_id = NEW.workspace_id AND c.owner_id = NEW.user_id
            AND c.trashed_at IS NULL AND c.archived_at IS NULL AND c.tools_held = 0
            AND NOT EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id AND cm.role = 'participant')
            AND EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
                WHERE m.workspace_id = c.workspace_id AND m.user_id = c.owner_id AND u.disabled_at IS NULL))
    OR EXISTS (SELECT 1 FROM agent_tool_approvals a WHERE a.id = NEW.id
        OR (a.conversation_id = NEW.conversation_id AND a.args_hash = NEW.args_hash AND a.targets = NEW.targets AND a.state IN ('pending', 'allowed')))
BEGIN
    SELECT RAISE(ABORT, 'a question is a new pending row of a conversation its owner can still use tools in and takes no other row''s place');
END;

DROP TRIGGER agent_tool_approvals_fixed;

-- Only the state moves, and only forward: answer, claim, expiry. The time of the answer is set once, with it, and is never missing from one; the hold's mark is set once, on a denied row.
CREATE TRIGGER agent_tool_approvals_fixed BEFORE UPDATE ON agent_tool_approvals
WHEN NEW.id IS NOT OLD.id OR NEW.workspace_id IS NOT OLD.workspace_id OR NEW.user_id IS NOT OLD.user_id
    OR NEW.conversation_id IS NOT OLD.conversation_id OR NEW.tool IS NOT OLD.tool OR NEW.class IS NOT OLD.class
    OR NEW.args_hash IS NOT OLD.args_hash OR NEW.targets IS NOT OLD.targets OR NEW.summary IS NOT OLD.summary
    OR NEW.created_at IS NOT OLD.created_at OR NEW.expires_at IS NOT OLD.expires_at
    OR (OLD.state = 'pending' AND NEW.state IN ('allowed', 'denied') AND NEW.answered_at IS NULL)
    OR NOT (NEW.answered_at IS OLD.answered_at
        OR (OLD.state = 'pending' AND OLD.answered_at IS NULL AND NEW.state IN ('allowed', 'denied') AND NEW.answered_at IS NOT NULL))
    OR NOT (NEW.held_at IS OLD.held_at
        OR (OLD.state = 'denied' AND NEW.state = 'denied' AND OLD.held_at IS NULL AND NEW.held_at IS NOT NULL))
    OR NOT (NEW.state IS OLD.state
        OR (OLD.state = 'pending' AND NEW.state IN ('allowed', 'denied', 'expired'))
        OR (OLD.state = 'allowed' AND NEW.state IN ('used', 'expired')))
BEGIN
    SELECT RAISE(ABORT, 'a question''s state only moves forward and nothing else of it changes');
END;

-- A refused ask over a cap is counted apart from a refusal for want of someone to ask: kind
-- 'approval_busy'. A CHECK can't be altered, so the table is rebuilt with the rows it has.
CREATE TABLE agent_activity_daily_v3 (
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    day TEXT NOT NULL CHECK (length(day) = 10),
    kind TEXT NOT NULL CHECK (kind IN ('tool', 'denial', 'approval_asked', 'approval_allowed', 'approval_denied', 'approval_expired', 'approval_unavailable', 'approval_busy')),
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
    count INTEGER NOT NULL CHECK (count >= 1),
    PRIMARY KEY (user_id, workspace_id, day, kind, name),
    CHECK (kind NOT LIKE 'approval\_%' ESCAPE '\' OR name IN ('write', 'destructive', 'external', 'browser', 'computer'))
) STRICT, WITHOUT ROWID;

INSERT INTO agent_activity_daily_v3 (user_id, workspace_id, day, kind, name, count)
SELECT user_id, workspace_id, day, kind, name, count FROM agent_activity_daily;

DROP TABLE agent_activity_daily;

ALTER TABLE agent_activity_daily_v3 RENAME TO agent_activity_daily;

CREATE INDEX agent_activity_daily_workspace ON agent_activity_daily (workspace_id, day);
CREATE INDEX agent_activity_daily_day ON agent_activity_daily (day);
