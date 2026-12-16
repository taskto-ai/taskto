-- Only a folder prepared by a worker which knows this key can be removed by expiry.
CREATE TABLE cli_copy_keys (
    conversation_id INTEGER PRIMARY KEY REFERENCES conversations (id) ON DELETE CASCADE,
    copy_key TEXT NOT NULL DEFAULT (lower(hex(randomblob(16))))
) STRICT;

-- Independent of the conversation and the runtime, but never of the owner or pairing.
CREATE TABLE cli_expiry (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    conversation_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    identity TEXT NOT NULL,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    node_id INTEGER REFERENCES nodes (id) ON DELETE CASCADE,
    copy_key TEXT NOT NULL DEFAULT '',
    retry_at INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX cli_expiry_due ON cli_expiry (retry_at, id);

CREATE TABLE cli_expired_stops (
    execution TEXT PRIMARY KEY REFERENCES node_turns (execution) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

CREATE TRIGGER cli_expired_stop_confirmed AFTER UPDATE OF stop_confirmed_at ON node_turns
WHEN NEW.stop_confirmed_at IS NOT NULL AND EXISTS (SELECT 1 FROM cli_expired_stops WHERE execution = NEW.execution)
BEGIN
    DELETE FROM node_turns WHERE execution = NEW.execution;
END;

CREATE TRIGGER cli_expire_copies BEFORE DELETE ON conversations
WHEN OLD.trashed_at IS NOT NULL AND OLD.purge_retry_at IS NOT NULL
    AND EXISTS (SELECT 1 FROM workspaces WHERE id = OLD.workspace_id)
BEGIN
    INSERT INTO cli_expiry (conversation_id, user_id, identity, workspace_id, node_id, copy_key)
    SELECT DISTINCT OLD.id, u.id, u.cli_identity, OLD.workspace_id, f.node_id, k.copy_key
    FROM cli_file_copies f JOIN cli_copy_keys k USING (conversation_id)
    JOIN users u ON u.id = OLD.owner_id
    WHERE f.conversation_id = OLD.id;

    -- A turn with a stop still owed keeps its proof for the stop reaper.
    DELETE FROM node_turns WHERE conversation_id = OLD.id AND user_id = OLD.owner_id
        AND workspace_id = OLD.workspace_id AND ended_at IS NOT NULL
        AND (stop_confirmed_at IS NOT NULL OR (end_kind = 'done' AND start_unknown = 0));
    INSERT INTO cli_expired_stops
    SELECT execution FROM node_turns WHERE conversation_id = OLD.id AND user_id = OLD.owner_id
        AND workspace_id = OLD.workspace_id AND ended_at IS NOT NULL;
END;
