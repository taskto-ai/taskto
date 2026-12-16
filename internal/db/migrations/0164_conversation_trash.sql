ALTER TABLE conversations ADD COLUMN trashed_at INTEGER;
ALTER TABLE conversations ADD COLUMN purge_retry_at INTEGER CHECK (purge_retry_at IS NULL OR trashed_at IS NOT NULL);
ALTER TABLE conversations ADD COLUMN trash_paused_at INTEGER;
ALTER TABLE conversations ADD COLUMN trash_paused_ms INTEGER NOT NULL DEFAULT 0;
CREATE INDEX conversations_expiry ON conversations (trashed_at) WHERE trashed_at IS NOT NULL;

CREATE TRIGGER conversations_keep_purged_id AFTER DELETE ON conversations
WHEN OLD.trashed_at IS NOT NULL
BEGIN
    UPDATE conversation_purge_floor SET last_id = max(last_id, OLD.id);
END;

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

CREATE TRIGGER trash_owner_disabled AFTER UPDATE OF disabled_at ON users WHEN NEW.disabled_at IS NOT NULL
BEGIN
    UPDATE conversations SET trash_paused_at = round(unixepoch('subsec') * 1000)
    WHERE owner_id = NEW.id
        AND trashed_at IS NOT NULL AND purge_retry_at IS NULL AND trash_paused_at IS NULL;
END;

CREATE TRIGGER trash_owner_left AFTER DELETE ON memberships
BEGIN
    UPDATE conversations SET trash_paused_at = round(unixepoch('subsec') * 1000)
    WHERE owner_id = OLD.user_id AND workspace_id = OLD.workspace_id
        AND trashed_at IS NOT NULL AND purge_retry_at IS NULL AND trash_paused_at IS NULL;
END;

CREATE TRIGGER trash_owner_enabled AFTER UPDATE OF disabled_at ON users WHEN NEW.disabled_at IS NULL AND OLD.disabled_at IS NOT NULL
BEGIN
    UPDATE conversations SET trash_paused_at = NULL,
        trash_paused_ms = trash_paused_ms + max(0, round(unixepoch('subsec') * 1000) - trash_paused_at)
    WHERE owner_id = NEW.id AND EXISTS (SELECT 1 FROM memberships WHERE user_id = NEW.id AND workspace_id = conversations.workspace_id)
        AND trashed_at IS NOT NULL AND purge_retry_at IS NULL AND trash_paused_at IS NOT NULL;
END;

CREATE TRIGGER trash_owner_rejoined AFTER INSERT ON memberships
BEGIN
    UPDATE conversations SET trash_paused_at = NULL,
        trash_paused_ms = trash_paused_ms + max(0, round(unixepoch('subsec') * 1000) - trash_paused_at)
    WHERE owner_id = NEW.user_id AND workspace_id = NEW.workspace_id AND EXISTS (SELECT 1 FROM users WHERE id = NEW.user_id AND disabled_at IS NULL)
        AND trashed_at IS NOT NULL AND purge_retry_at IS NULL AND trash_paused_at IS NOT NULL;
END;
