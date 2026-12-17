ALTER TABLE assistant_starts ADD COLUMN concluded INTEGER NOT NULL DEFAULT 0 CHECK (concluded IN (0,1));

CREATE TABLE assistant_batches (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    token_id INTEGER NOT NULL REFERENCES access_tokens(id) ON DELETE CASCADE,
    revision TEXT NOT NULL,
    start_id INTEGER UNIQUE REFERENCES assistant_starts(id) ON DELETE CASCADE,
    request_id INTEGER,
    state TEXT NOT NULL CHECK (state IN ('pending','open'))
) STRICT;
CREATE INDEX assistant_batches_by_token ON assistant_batches(token_id,state);
CREATE TRIGGER assistant_batches_end_with_scope AFTER UPDATE OF scope_revision ON access_tokens
BEGIN
    DELETE FROM assistant_batches WHERE token_id=NEW.id;
END;

CREATE TABLE assistant_batch_items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    batch_id INTEGER NOT NULL REFERENCES assistant_batches(id) ON DELETE CASCADE,
    item_key TEXT NOT NULL,
    title TEXT NOT NULL,
    prompt TEXT NOT NULL,
    provider TEXT NOT NULL,
    model TEXT NOT NULL,
    effort TEXT NOT NULL,
    done_when TEXT NOT NULL,
    folder TEXT NOT NULL,
    space_id INTEGER NOT NULL,
    depends_on TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('queued','started','failed')),
    conversation_id INTEGER UNIQUE REFERENCES conversations(id) ON DELETE SET NULL,
    UNIQUE (batch_id, item_key)
) STRICT;
