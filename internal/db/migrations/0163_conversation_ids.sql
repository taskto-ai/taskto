-- Old links, tabs and drafts must not address the next conversation after a purge.
CREATE TABLE conversation_purge_floor (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    last_id INTEGER NOT NULL
) STRICT;
INSERT INTO conversation_purge_floor VALUES (1, 0);

CREATE VIEW next_conversation AS
SELECT max(last_id, coalesce((SELECT max(id) FROM conversations), 0)) + 1 AS id FROM conversation_purge_floor;

CREATE TRIGGER conversations_reject_reused_id AFTER INSERT ON conversations
WHEN NEW.id <= (SELECT last_id FROM conversation_purge_floor)
BEGIN
    SELECT RAISE(ABORT, 'conversation id was retired');
END;
