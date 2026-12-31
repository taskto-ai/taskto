CREATE TABLE conversation_suggestions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    conversation_id INTEGER NOT NULL,
    author_id INTEGER NOT NULL,
    content TEXT NOT NULL,
    FOREIGN KEY (conversation_id, author_id) REFERENCES conversation_members (conversation_id, user_id) ON DELETE CASCADE
) STRICT;
CREATE INDEX suggestions_by_chat ON conversation_suggestions(conversation_id,author_id);
CREATE TRIGGER suggestions_role AFTER UPDATE OF role ON conversation_members WHEN NEW.role <> 'viewer' BEGIN
    DELETE FROM conversation_suggestions WHERE conversation_id=NEW.conversation_id AND author_id=NEW.user_id;
END;
CREATE TRIGGER suggestions_disable AFTER UPDATE OF disabled_at ON users WHEN NEW.disabled_at IS NOT NULL BEGIN
    DELETE FROM conversation_suggestions WHERE author_id=NEW.id OR conversation_id IN (SELECT id FROM conversations WHERE owner_id=NEW.id);
END;
CREATE TRIGGER suggestions_trash AFTER UPDATE OF trashed_at ON conversations WHEN NEW.trashed_at IS NOT NULL BEGIN
    DELETE FROM conversation_suggestions WHERE conversation_id=NEW.id;
END;
CREATE TRIGGER suggestions_owner_left AFTER DELETE ON memberships BEGIN
    DELETE FROM conversation_suggestions WHERE conversation_id IN (SELECT id FROM conversations WHERE owner_id=OLD.user_id AND workspace_id=OLD.workspace_id);
END;
