-- What the server knows of the owner's private space in a conversation, for the owner's share
-- dialog only:
-- was_read: a tool returned text of it, or an app of that space started the conversation.
-- files_sent: a coding agent had a copy of the space's files; which ones it opened isn't known.
-- unrecorded: the conversation has text from before this table, when nothing was recorded.
-- A conversation with no row is from before this migration, so it counts as unrecorded and never as
-- one that read nothing. The trigger gives every new conversation its row, whatever code makes it.
-- The values only go up, and follow the text into another conversation of the same owner.
CREATE TABLE conversation_private_reads (
    conversation_id INTEGER PRIMARY KEY REFERENCES conversations (id) ON DELETE CASCADE,
    was_read        INTEGER NOT NULL DEFAULT 0 CHECK (was_read IN (0, 1)),
    files_sent      INTEGER NOT NULL DEFAULT 0 CHECK (files_sent IN (0, 1)),
    unrecorded      INTEGER NOT NULL DEFAULT 0 CHECK (unrecorded IN (0, 1))
) STRICT;

CREATE TRIGGER conversations_start_private_reads AFTER INSERT ON conversations
BEGIN
    INSERT INTO conversation_private_reads (conversation_id) VALUES (NEW.id);
END;
