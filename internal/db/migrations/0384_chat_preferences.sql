-- What a person's new chats start with in one workspace (docs/api.md#chat-preferences). It hangs off
-- the membership, so leaving the workspace drops the row, the default permission included, and a
-- person who comes back starts from the defaults. No row means the defaults.
--
-- cli_permissions is the person's own standing answer to the coding CLIs' questions. Only their own
-- browser session writes it (docs/agent-safety.md), and it is copied to a chat when the chat is
-- created, after the workspace's agent policy was asked again.
CREATE TABLE chat_preferences (
    workspace_id     INTEGER NOT NULL,
    user_id          INTEGER NOT NULL,
    agent_profile_id INTEGER REFERENCES agent_profiles (id) ON DELETE SET NULL,
    provider         TEXT CHECK (provider IS NULL OR length(provider) BETWEEN 1 AND 256),
    model_id         TEXT CHECK (model_id IS NULL OR length(model_id) BETWEEN 1 AND 256),
    effort           TEXT CHECK (effort IS NULL OR effort IN ('low', 'medium', 'high')),
    cli_permissions  TEXT NOT NULL DEFAULT 'ask' CHECK (cli_permissions IN ('ask', 'allow_all')),
    agent_activity   TEXT NOT NULL DEFAULT 'collapsed' CHECK (agent_activity IN ('collapsed', 'while_working', 'hidden')),
    updated_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (workspace_id, user_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES memberships (workspace_id, user_id) ON DELETE CASCADE,
    CHECK ((provider IS NULL) = (model_id IS NULL))
) STRICT;

CREATE INDEX chat_preferences_by_profile ON chat_preferences (agent_profile_id) WHERE agent_profile_id IS NOT NULL;

-- Why a chat didn't start with one of its owner's defaults: a JSON list of closed codes, so the
-- owner still sees the reason after the chat is opened again. NULL when nothing fell back.
ALTER TABLE conversations ADD COLUMN start_notes TEXT
    CHECK (start_notes IS NULL OR (json_valid(start_notes) AND json_type(start_notes) = 'array'));
