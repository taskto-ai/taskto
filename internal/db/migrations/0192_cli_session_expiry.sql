ALTER TABLE cli_expiry ADD COLUMN generation INTEGER;
ALTER TABLE cli_expiry ADD COLUMN session_id TEXT NOT NULL DEFAULT '';

-- A hand-off can overwrite a session even though its transcript is still on disk.
CREATE TABLE cli_session_history (
    conversation_id INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    account_id INTEGER NOT NULL REFERENCES cli_accounts (id) ON DELETE CASCADE,
    generation INTEGER NOT NULL,
    session_id TEXT NOT NULL,
    PRIMARY KEY (conversation_id, account_id, generation, session_id)
) STRICT, WITHOUT ROWID;

CREATE TRIGGER cli_remember_session BEFORE UPDATE OF session_id ON cli_sessions
WHEN OLD.session_id <> NEW.session_id AND length(OLD.session_id) = 36
BEGIN
    INSERT INTO cli_session_history VALUES (OLD.conversation_id, OLD.account_id, OLD.generation, OLD.session_id)
    ON CONFLICT DO NOTHING;
END;

CREATE VIEW cli_transcripts AS
SELECT conversation_id, account_id, generation, session_id FROM cli_sessions
UNION ALL
SELECT conversation_id, account_id, generation, session_id FROM cli_session_history;
CREATE INDEX cli_history_session ON cli_session_history (generation, session_id);
CREATE INDEX cli_current_session ON cli_sessions (generation, session_id);

CREATE TRIGGER cli_expire_sessions BEFORE DELETE ON conversations
WHEN OLD.trashed_at IS NOT NULL AND OLD.purge_retry_at IS NOT NULL
    AND EXISTS (SELECT 1 FROM workspaces WHERE id = OLD.workspace_id)
BEGIN
    INSERT INTO cli_expiry (conversation_id, user_id, identity, workspace_id, node_id, generation, session_id)
    SELECT DISTINCT OLD.id, u.id, u.cli_identity, OLD.workspace_id, a.node_id, a.generation, s.session_id
    FROM cli_transcripts s
    JOIN cli_accounts a ON a.id = s.account_id AND a.generation = s.generation AND a.user_id = OLD.owner_id
    JOIN users u ON u.id = OLD.owner_id
    WHERE s.conversation_id = OLD.id AND a.cli IN ('claude', 'codex') AND length(s.session_id) = 36
        AND NOT EXISTS (SELECT 1 FROM cli_transcripts other WHERE other.generation = s.generation
            AND other.session_id = s.session_id AND other.conversation_id <> OLD.id);
END;
