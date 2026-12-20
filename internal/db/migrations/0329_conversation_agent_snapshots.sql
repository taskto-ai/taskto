-- A server that only knows the profile tables must refuse this database:
-- it cannot apply a conversation's saved skill selection. Deleting the source
-- profile still clears profile_id through its foreign key.
CREATE TRIGGER conversation_agents_fixed_snapshot
BEFORE UPDATE OF conversation_id, scope, space_id, name, title, icon, instructions, skills_mode, skill_ids, captured_at
ON conversation_agents
BEGIN
    SELECT RAISE(ABORT, 'a conversation keeps its captured agent');
END;
