-- When the owner answered a question, so that a refused call is not asked again at once: a call the owner
-- denied is refused for a short while (internal/toolapproval, DenyHold) instead of being a new question.
ALTER TABLE agent_tool_approvals ADD COLUMN answered_at INTEGER;

DROP TRIGGER agent_tool_approvals_fixed;

-- Only the state moves, and only forward: answer, claim, expiry. The time of the answer is set once, with it.
CREATE TRIGGER agent_tool_approvals_fixed BEFORE UPDATE ON agent_tool_approvals
WHEN NEW.id IS NOT OLD.id OR NEW.workspace_id IS NOT OLD.workspace_id OR NEW.user_id IS NOT OLD.user_id
    OR NEW.conversation_id IS NOT OLD.conversation_id OR NEW.tool IS NOT OLD.tool OR NEW.class IS NOT OLD.class
    OR NEW.args_hash IS NOT OLD.args_hash OR NEW.targets IS NOT OLD.targets OR NEW.summary IS NOT OLD.summary
    OR NEW.created_at IS NOT OLD.created_at OR NEW.expires_at IS NOT OLD.expires_at
    OR NOT (NEW.answered_at IS OLD.answered_at
        OR (OLD.state = 'pending' AND OLD.answered_at IS NULL AND NEW.state IN ('allowed', 'denied') AND NEW.answered_at IS NOT NULL))
    OR NOT (NEW.state IS OLD.state
        OR (OLD.state = 'pending' AND NEW.state IN ('allowed', 'denied', 'expired'))
        OR (OLD.state = 'allowed' AND NEW.state IN ('used', 'expired')))
BEGIN
    SELECT RAISE(ABORT, 'a question''s state only moves forward and nothing else of it changes');
END;
