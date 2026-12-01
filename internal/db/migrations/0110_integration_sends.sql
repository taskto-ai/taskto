CREATE TABLE integration_sends (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    integration_id INTEGER REFERENCES integrations (id) ON DELETE SET NULL,
    app_id INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    record_id INTEGER NOT NULL REFERENCES app_rows (id) ON DELETE CASCADE,
    effect_id INTEGER UNIQUE REFERENCES app_effects (id) ON DELETE SET NULL,
    state TEXT NOT NULL CHECK (state IN ('sending', 'sent', 'unknown', 'failed')),
    provider_message_id TEXT,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    ended_at TEXT,
    CHECK ((state = 'sending' AND ended_at IS NULL AND provider_message_id IS NULL) OR
           (state = 'sent' AND ended_at IS NOT NULL) OR
           (state IN ('unknown', 'failed') AND ended_at IS NOT NULL AND provider_message_id IS NULL))
) STRICT;
