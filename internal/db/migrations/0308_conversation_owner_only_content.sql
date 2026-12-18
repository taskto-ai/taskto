ALTER TABLE conversations ADD COLUMN owner_only_content INTEGER NOT NULL DEFAULT 0 CHECK (owner_only_content IN (0, 1));

CREATE TRIGGER conversation_members_refuse_owner_only_content BEFORE INSERT ON conversation_members
WHEN EXISTS (SELECT 1 FROM conversations WHERE id = NEW.conversation_id AND owner_only_content = 1)
BEGIN
    SELECT RAISE(ABORT, 'conversation holds content only its owner may read');
END;
