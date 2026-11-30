-- Verified inbound messages of a messages integration (docs/integrations.md): what its webhook
-- route accepted, kept once and in normalized form, for the worker that hands each one to the
-- apps.
--
-- The raw body is never stored. The text of a message (subject, body, the sender's name and
-- address) is kept only while the message waits or runs: the schema refuses a finished row that
-- still has it, so what an app keeps is the record the app made, never a second copy here.
CREATE TABLE integration_messages (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    integration_id      INTEGER NOT NULL REFERENCES integrations (id) ON DELETE CASCADE,
    provider_message_id TEXT NOT NULL CHECK (length(provider_message_id) BETWEEN 1 AND 255),
    source              TEXT NOT NULL CHECK (source IN ('webhook', 'poll')),
    channel             TEXT NOT NULL CHECK (channel IN ('email', 'whatsapp', 'instagram')),
    thread_key          TEXT NOT NULL CHECK (length(thread_key) BETWEEN 1 AND 255),
    from_address        TEXT CHECK (from_address IS NULL OR length(from_address) BETWEEN 1 AND 320),
    from_name           TEXT CHECK (from_name IS NULL OR length(from_name) <= 200),
    subject             TEXT CHECK (subject IS NULL OR length(subject) <= 998),
    body                TEXT CHECK (body IS NULL OR length(body) <= 65536),
    attachments         INTEGER NOT NULL DEFAULT 0 CHECK (attachments BETWEEN 0 AND 100),
    occurred_at         TEXT NOT NULL,
    received_at         TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    state               TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'running', 'applied', 'ignored', 'failed')),
    attempts            INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    lease               INTEGER NOT NULL DEFAULT 0,
    lease_until         TEXT,
    next_attempt_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    error_code          TEXT,
    error_params        TEXT CHECK (error_params IS NULL OR json_valid(error_params)),
    processed_at        TEXT,
    UNIQUE (integration_id, provider_message_id),
    CHECK (state IN ('pending', 'running') OR (from_address IS NULL AND from_name IS NULL AND subject IS NULL AND body IS NULL))
) STRICT;

CREATE INDEX integration_messages_due ON integration_messages (state, next_attempt_at);

CREATE INDEX integration_messages_by_integration ON integration_messages (integration_id, id);
