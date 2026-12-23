-- accepted_cli is the coding CLI the owner accepted for this conversation; it exists only with the conversation.
-- cli_turn is the last CLI turn the conversation started, so that a token runs one at a time.
ALTER TABLE assistant_starts ADD COLUMN accepted_cli TEXT CHECK (accepted_cli IS NULL OR (accepted_cli <> '' AND conversation_id IS NOT NULL));
ALTER TABLE assistant_starts ADD COLUMN cli_turn TEXT;

-- Sharing or archiving ends the assistant's right to further CLI turns for good, not only while it lasts.
CREATE TRIGGER assistant_cli_ends_when_shared AFTER INSERT ON conversation_members
BEGIN
    UPDATE assistant_starts SET concluded = 1 WHERE conversation_id = NEW.conversation_id AND accepted_cli IS NOT NULL;
END;
CREATE TRIGGER assistant_cli_ends_when_archived AFTER UPDATE OF archived_at, trashed_at ON conversations
WHEN NEW.archived_at IS NOT NULL OR NEW.trashed_at IS NOT NULL
BEGIN
    UPDATE assistant_starts SET concluded = 1 WHERE conversation_id = NEW.id AND accepted_cli IS NOT NULL;
END;
