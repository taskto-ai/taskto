ALTER TABLE conversations ADD COLUMN trashed_at INTEGER;
ALTER TABLE conversations ADD COLUMN purge_retry_at INTEGER CHECK (purge_retry_at IS NULL OR trashed_at IS NOT NULL);
CREATE INDEX conversations_expiry ON conversations (trashed_at) WHERE trashed_at IS NOT NULL;

-- Old links, tabs and drafts must not address the next conversation after a purge.
CREATE TABLE conversation_purge_floor (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    last_id INTEGER NOT NULL
) STRICT;
INSERT INTO conversation_purge_floor VALUES (1, 0);
CREATE TRIGGER conversations_keep_purged_id AFTER DELETE ON conversations
WHEN OLD.trashed_at IS NOT NULL
BEGIN
    UPDATE conversation_purge_floor SET last_id = max(last_id, OLD.id);
END;

CREATE VIEW next_conversation AS
SELECT max(last_id, coalesce((SELECT max(id) FROM conversations), 0)) + 1 AS id FROM conversation_purge_floor;

CREATE TRIGGER conversations_trash AFTER UPDATE OF trashed_at ON conversations
WHEN NEW.trashed_at IS NOT NULL
BEGIN
    DELETE FROM search_conversations WHERE conversation_id = NEW.id;
    DELETE FROM search_conversation_queue WHERE conversation_id = NEW.id;
    UPDATE search_conversation_revisions SET revision = revision + 1 WHERE conversation_id = NEW.id;
END;

CREATE TRIGGER conversations_restore AFTER UPDATE OF trashed_at ON conversations
WHEN NEW.trashed_at IS NULL AND OLD.trashed_at IS NOT NULL
BEGIN
    INSERT OR IGNORE INTO search_conversation_queue (conversation_id) VALUES (NEW.id);
END;

CREATE TRIGGER conversations_no_share_in_trash BEFORE INSERT ON conversation_members
WHEN EXISTS (SELECT 1 FROM conversations WHERE id = NEW.conversation_id AND trashed_at IS NOT NULL)
BEGIN
    SELECT RAISE(ABORT, 'cannot share a conversation in trash');
END;

DROP VIEW node_turn_admissible;
CREATE VIEW node_turn_admissible AS
SELECT n.id AS node_id, n.user_id AS user_id, g.workspace_id AS workspace_id, c.id AS conversation_id
FROM nodes n
JOIN users u ON u.id = n.user_id AND u.cli_identity = n.identity AND u.disabled_at IS NULL
JOIN node_workspaces g ON g.node_id = n.id
JOIN conversations c ON c.workspace_id = g.workspace_id AND c.owner_id = n.user_id AND c.archived_at IS NULL AND c.trashed_at IS NULL
WHERE n.confirmed_at IS NOT NULL AND n.removed_at IS NULL
    AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id = n.user_id);
