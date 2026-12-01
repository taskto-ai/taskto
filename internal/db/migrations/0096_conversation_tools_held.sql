-- A conversation that others could post in keeps its tools, browser and CLI accounts off
-- until the agent has finished what they started, even after the last participant was
-- removed or became a reader: work they put in the agent's queue is still theirs.
ALTER TABLE conversations ADD COLUMN tools_held INTEGER NOT NULL DEFAULT 0 CHECK (tools_held IN (0, 1));

CREATE TRIGGER conversation_members_hold_tools_on_remove
AFTER DELETE ON conversation_members
WHEN old.role = 'participant'
BEGIN
    UPDATE conversations SET tools_held = 1 WHERE id = old.conversation_id;
END;

CREATE TRIGGER conversation_members_hold_tools_on_change
AFTER UPDATE OF role ON conversation_members
WHEN old.role = 'participant' AND new.role <> 'participant'
BEGIN
    UPDATE conversations SET tools_held = 1 WHERE id = old.conversation_id;
END;
