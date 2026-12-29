-- A conversation's id is retired whichever way the conversation is deleted: the trash, its owner's
-- or its workspace's purge, a cascade, or a start that was undone. 0164 retired only those in the
-- trash, so the id of any other could go to the next conversation, with what is still kept by it.
DROP TRIGGER conversations_keep_purged_id;
CREATE TRIGGER conversations_keep_purged_id AFTER DELETE ON conversations
BEGIN
    UPDATE conversation_purge_floor SET last_id = OLD.id WHERE last_id < OLD.id;
END;

-- What was deleted before this ran left its id only where the server wrote it with no foreign key.
-- A number of more than 15 digits was never given to a conversation (a card's link takes any), and
-- would leave no ids to give, so it is not counted.
UPDATE conversation_purge_floor SET last_id = max(last_id, coalesce((
    SELECT max(id) FROM (
        SELECT conversation_id AS id FROM node_turns
        UNION ALL SELECT conversation_id FROM app_agent_turns
        UNION ALL SELECT conversation_id FROM cli_expiry
        UNION ALL SELECT target_id FROM audit_events WHERE target_type = 'conversation'
        UNION ALL SELECT CAST(target AS INTEGER) FROM card_links WHERE kind = 'conversation'
        UNION ALL SELECT CAST(dedupe_key AS INTEGER) FROM scheduled_jobs
            WHERE kind IN ('cli.files.cleanup', 'conversation.limit')
        UNION ALL SELECT json_extract(ref, '$.conversation') FROM notifications
            WHERE json_type(ref, '$.conversation') = 'integer'
    ) WHERE id <= 999999999999999), 0));
