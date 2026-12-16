CREATE TABLE conversation_publications (
    conversation_id INTEGER PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
    agent_id INTEGER NOT NULL,
    owner_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    version INTEGER NOT NULL CHECK (version > 0),
    token_hash TEXT UNIQUE,
    token_sealed BLOB,
    messages TEXT,
    updated_at TEXT NOT NULL,
    CHECK ((token_hash IS NULL AND token_sealed IS NULL AND messages IS NULL)
        OR (token_hash IS NOT NULL AND token_sealed IS NOT NULL AND messages IS NOT NULL AND json_valid(messages)))
) STRICT;
