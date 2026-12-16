CREATE TABLE conversation_delegations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    parent_id INTEGER NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    submission INTEGER NOT NULL DEFAULT 0,
    request_id TEXT NOT NULL DEFAULT '',
    proof TEXT NOT NULL DEFAULT '',
    recorded INTEGER NOT NULL DEFAULT 0,
    closed INTEGER NOT NULL DEFAULT 0,
    answer_entry INTEGER NOT NULL DEFAULT 0,
    joined INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE UNIQUE INDEX delegation_submission ON conversation_delegations(parent_id, submission) WHERE submission <> 0;

CREATE UNIQUE INDEX delegation_request ON conversation_delegations(parent_id, request_id) WHERE request_id <> '';

ALTER TABLE conversation_children ADD COLUMN delegation INTEGER REFERENCES conversation_delegations(id) ON DELETE CASCADE;
ALTER TABLE conversation_children ADD COLUMN target TEXT NOT NULL DEFAULT '';
ALTER TABLE conversation_children ADD COLUMN reply TEXT NOT NULL DEFAULT '';
ALTER TABLE conversation_children ADD COLUMN round INTEGER NOT NULL DEFAULT 1;
ALTER TABLE conversation_children ADD COLUMN from_owner INTEGER NOT NULL DEFAULT 0;
ALTER TABLE conversation_children ADD COLUMN question TEXT NOT NULL DEFAULT '';
ALTER TABLE conversation_children ADD COLUMN waiting INTEGER NOT NULL DEFAULT 0;
ALTER TABLE conversation_children ADD COLUMN disposition TEXT NOT NULL DEFAULT '';
CREATE INDEX child_delegation ON conversation_children(delegation);
CREATE TABLE conversation_child_files (
    child INTEGER NOT NULL REFERENCES conversation_children ON DELETE CASCADE,
    path TEXT NOT NULL,
    PRIMARY KEY(child,path)
) STRICT;

CREATE TRIGGER delegation_archive AFTER UPDATE OF archived_at ON conversations
WHEN NEW.archived_at IS NOT NULL
BEGIN
    UPDATE conversation_delegations SET closed=1 WHERE parent_id=NEW.id;
END;

CREATE TRIGGER delegation_share AFTER INSERT ON conversation_members
BEGIN
    UPDATE conversation_delegations SET closed=1 WHERE parent_id=NEW.conversation_id;
END;

ALTER TABLE conversation_child_aborts ADD COLUMN request_id TEXT NOT NULL DEFAULT '';

DROP TRIGGER children_keep_abort;
CREATE TRIGGER children_keep_abort BEFORE DELETE ON conversations
BEGIN
    INSERT OR IGNORE INTO conversation_child_aborts(child_id, owner_id, workspace_id, agent_id, submission, generation, folder, request_id)
    SELECT b.id, b.owner_id, b.workspace_id, c.agent_id, coalesce(c.origin_submission, 0), b.generation, b.folder,
        CASE WHEN b.round > 1 THEN 'origin:child:' || b.id || ':' || b.round ELSE 'origin:child:' || b.id END
    FROM conversation_children b JOIN conversations c ON c.origin = 'child:' || b.id AND c.origin_kind = 'child'
        AND c.workspace_id = b.workspace_id AND c.owner_id = b.owner_id
    WHERE (b.parent_id = OLD.id OR c.id = OLD.id) AND b.state IN ('starting','running','stopping')
        AND EXISTS (SELECT 1 FROM users WHERE id = b.owner_id)
        AND EXISTS (SELECT 1 FROM workspaces WHERE id = b.workspace_id);
    UPDATE conversation_children SET state = 'failed', prompt = ''
    WHERE OLD.origin_kind = 'child' AND OLD.origin = 'child:' || id AND state IN ('starting','running','stopping');
END;
