-- The model revision a CLI turn's chain reached with each write of the conversation's model
-- that it made, kept so that a chain that is reattached after a restart takes up the
-- revision from writes that completed, never from the existence of a replacement turn.
CREATE TABLE cli_model_writes (
    conversation_id INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    turn_id TEXT NOT NULL,
    revision INTEGER NOT NULL,
    PRIMARY KEY (conversation_id, turn_id)
);
