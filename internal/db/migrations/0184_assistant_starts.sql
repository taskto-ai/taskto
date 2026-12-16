CREATE TABLE assistant_starts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    token_id INTEGER NOT NULL REFERENCES access_tokens(id) ON DELETE CASCADE,
    revision TEXT NOT NULL,
    expires_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now','+1 day')),
    state TEXT NOT NULL CHECK (state IN ('pending','starting','declined','started','failed')),
    request TEXT,
    conversation_id INTEGER UNIQUE REFERENCES conversations(id) ON DELETE CASCADE,
    submission INTEGER
) STRICT;
CREATE INDEX assistant_starts_by_token ON assistant_starts(token_id,state);
CREATE TRIGGER assistant_cancel_pending AFTER UPDATE OF scope_revision ON access_tokens
BEGIN
    DELETE FROM assistant_starts WHERE token_id=NEW.id AND conversation_id IS NULL;
END;

CREATE TRIGGER assistant_release_after_takeover
AFTER UPDATE OF tools_held ON conversations WHEN NEW.tools_held=0
BEGIN
    DELETE FROM assistant_starts WHERE conversation_id=NEW.id;
END;
