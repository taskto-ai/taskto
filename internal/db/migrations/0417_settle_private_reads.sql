-- The conversations whose private_reads can't be told from conversation_private_reads alone: those
-- with text from before migration 0416. The background pass that reads older histories
-- (internal/conversations, settle_private_reads.go) looks each one up once and removes its row, after
-- writing what the history proves: a read, or that there was none. When it proves neither, only the
-- row here goes and the conversation stays unrecorded. A conversation in which a read is already
-- recorded has nothing left to find.
-- This only fills a narrow table, so the upgrade reads no history and rewrites no conversation.
CREATE TABLE private_reads_to_settle (
    conversation_id INTEGER PRIMARY KEY REFERENCES conversations (id) ON DELETE CASCADE
) STRICT;

INSERT INTO private_reads_to_settle (conversation_id)
SELECT c.id FROM conversations c LEFT JOIN conversation_private_reads p ON p.conversation_id = c.id
WHERE p.conversation_id IS NULL OR (p.unrecorded = 1 AND p.was_read = 0);
