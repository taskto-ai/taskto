-- A conversation's id is retired whichever way the conversation is deleted: the trash, its owner's
-- or its workspace's purge, a cascade, or a start that was undone. 0164 retired only those in the
-- trash, so the id of any other could go to the next conversation, with what is still kept by it.
DROP TRIGGER conversations_keep_purged_id;
CREATE TRIGGER conversations_keep_purged_id AFTER DELETE ON conversations
BEGIN
    UPDATE conversation_purge_floor SET last_id = OLD.id WHERE last_id < OLD.id;
END;

-- What was deleted before this ran left its id only where the server wrote it with no foreign key.
UPDATE conversation_purge_floor SET last_id = max(last_id,
    coalesce((SELECT max(conversation_id) FROM node_turns), 0),
    coalesce((SELECT max(conversation_id) FROM app_agent_turns), 0),
    coalesce((SELECT max(conversation_id) FROM cli_expiry), 0),
    coalesce((SELECT max(target_id) FROM audit_events WHERE target_type = 'conversation'), 0));
