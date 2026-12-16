CREATE TABLE conversation_delegations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    parent_id INTEGER NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    submission INTEGER NOT NULL,
    closed INTEGER NOT NULL DEFAULT 0,
    answer_entry INTEGER NOT NULL DEFAULT 0,
    joined INTEGER NOT NULL DEFAULT 0,
    UNIQUE(parent_id, submission)
) STRICT;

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
