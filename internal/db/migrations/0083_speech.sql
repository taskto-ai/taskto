-- Spoken replies: each workspace's text-to-speech settings (internal/speech, docs/speech.md).
CREATE TABLE speech_settings (
    workspace_id INTEGER PRIMARY KEY REFERENCES workspaces (id) ON DELETE CASCADE,
    engine       TEXT NOT NULL DEFAULT 'local',
    api_base_url TEXT NOT NULL DEFAULT 'https://api.openai.com/v1',
    api_model    TEXT NOT NULL DEFAULT 'tts-1',
    api_voice    TEXT NOT NULL DEFAULT 'alloy',
    -- Sealed with the server key, its associated data naming the workspace and the column.
    api_key      BLOB,
    updated_by   INTEGER REFERENCES users (id) ON DELETE SET NULL,
    updated_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) STRICT;
