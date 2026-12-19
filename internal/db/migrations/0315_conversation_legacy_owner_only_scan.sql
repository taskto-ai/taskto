-- owner_only_scan = 1: the conversation existed before its history was classified for
-- owner-only content (cloud-file text, the personal browser's pages). Such a conversation
-- is treated as holding it: it can't gain members, its public link isn't served, and its readers
-- don't see an assistant reply, a tool result or a compaction summary until the scan finishes.
-- reader_hold_from: the first entry that holds owner-only content, set by that scan for a
-- conversation others already read; from that entry on, readers don't see assistant replies or tool results.
ALTER TABLE conversations ADD COLUMN owner_only_scan INTEGER NOT NULL DEFAULT 0 CHECK (owner_only_scan IN (0, 1));
ALTER TABLE conversations ADD COLUMN reader_hold_from INTEGER CHECK (reader_hold_from IS NULL OR reader_hold_from >= 1);

UPDATE conversations SET owner_only_scan = 1;

CREATE INDEX conversations_owner_only_scan ON conversations (id) WHERE owner_only_scan = 1;

DROP TRIGGER conversation_members_refuse_owner_only_content;

CREATE TRIGGER conversation_members_refuse_owner_only_content BEFORE INSERT ON conversation_members
WHEN EXISTS (SELECT 1 FROM conversations WHERE id = NEW.conversation_id AND (owner_only_content = 1 OR owner_only_scan = 1))
BEGIN
    SELECT RAISE(ABORT, 'conversation holds content only its owner may read');
END;
