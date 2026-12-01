CREATE TABLE conversation_mention_bindings (
    conversation_id INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    agent_id INTEGER NOT NULL,
    request_id TEXT NOT NULL CHECK (length(request_id) BETWEEN 1 AND 128),
    sender_id INTEGER REFERENCES users (id) ON DELETE SET NULL,
    recipients TEXT NOT NULL CHECK (length(recipients) <= 421),
    PRIMARY KEY (conversation_id, agent_id, request_id)
) STRICT;
