-- The cloud files a conversation's agent read through read_file, for its owner: the file's reference
-- (drive:<integration>:<id>), the source's display name at the time of the read, the modified time the
-- provider reported (NULL when it reported none) and when the server last retrieved it. Metadata only:
-- never a file's name, text or link. A row is written by the server (internal/conversations,
-- RecordFileReads) only for a read that returned the file's text, after the conversation was marked as
-- holding owner-only content and any approval of the call was checked again, and only while the
-- conversation is still its owner's alone; a newer read's metadata is never replaced by an older one's.
-- The agent never writes one, and a row goes with its conversation.
CREATE TABLE conversation_file_reads (
    conversation_id INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    ref             TEXT NOT NULL CHECK (length(ref) BETWEEN 1 AND 1024),
    source          TEXT NOT NULL CHECK (length(source) BETWEEN 1 AND 100),
    modified_at     TEXT CHECK (modified_at IS NULL OR length(modified_at) = 24),
    retrieved_at    TEXT NOT NULL CHECK (length(retrieved_at) = 24),
    PRIMARY KEY (conversation_id, ref)
) STRICT, WITHOUT ROWID;

CREATE INDEX conversation_file_reads_retrieved ON conversation_file_reads (conversation_id, retrieved_at);
