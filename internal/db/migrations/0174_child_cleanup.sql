CREATE TABLE conversation_child_aborts (
    child_id INTEGER PRIMARY KEY,
    owner_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
    workspace_id INTEGER NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    agent_id INTEGER NOT NULL,
    submission INTEGER NOT NULL,
    generation INTEGER NOT NULL,
    folder TEXT NOT NULL
) STRICT;

CREATE INDEX child_aborts_owner ON conversation_child_aborts(owner_id, workspace_id);

CREATE TRIGGER children_keep_abort BEFORE DELETE ON conversations
BEGIN
    INSERT OR IGNORE INTO conversation_child_aborts
    SELECT b.id, b.owner_id, b.workspace_id, c.agent_id, coalesce(c.origin_submission, 0), b.generation, b.folder
    FROM conversation_children b JOIN conversations c ON c.origin = 'child:' || b.id AND c.origin_kind = 'child'
        AND c.workspace_id = b.workspace_id AND c.owner_id = b.owner_id
    WHERE (b.parent_id = OLD.id OR c.id = OLD.id) AND b.state IN ('starting','running','stopping')
        AND EXISTS (SELECT 1 FROM users WHERE id = b.owner_id)
        AND EXISTS (SELECT 1 FROM workspaces WHERE id = b.workspace_id);
    UPDATE conversation_children SET state = 'failed', prompt = ''
    WHERE OLD.origin_kind = 'child' AND OLD.origin = 'child:' || id AND state IN ('starting','running','stopping');
END;

CREATE TRIGGER children_archive AFTER UPDATE OF archived_at ON conversations
WHEN NEW.archived_at IS NOT NULL
BEGIN
    UPDATE conversation_children SET state = 'stopping', prompt = ''
    WHERE (parent_id = NEW.id OR NEW.origin = 'child:' || id) AND state IN ('queued','starting','running');
END;

CREATE TRIGGER children_share AFTER INSERT ON conversation_members
BEGIN
    UPDATE conversation_children SET state = 'stopping', prompt = ''
    WHERE (parent_id = NEW.conversation_id OR 'child:' || id = (SELECT origin FROM conversations WHERE id = NEW.conversation_id))
        AND state IN ('queued','starting','running');
END;

CREATE TRIGGER children_demote AFTER UPDATE OF role ON space_members
WHEN NEW.role = 'viewer'
BEGIN
    UPDATE conversation_children SET state = 'stopping', prompt = ''
    WHERE owner_id = NEW.user_id AND space_id = NEW.space_id AND state IN ('queued','starting','running');
END;

ALTER TABLE conversation_children ADD COLUMN failures INTEGER NOT NULL DEFAULT 0;

CREATE TRIGGER children_archive_space AFTER UPDATE OF archived_at ON spaces
WHEN NEW.archived_at IS NOT NULL
BEGIN
    UPDATE conversation_children SET state = 'stopping', prompt = ''
    WHERE generation = NEW.generation AND state IN ('queued','starting','running');
END;
