CREATE TABLE integration_mailbox_refusals (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    integration_id INTEGER NOT NULL UNIQUE REFERENCES integrations(id) ON DELETE CASCADE,
    revision INTEGER NOT NULL
) STRICT;
