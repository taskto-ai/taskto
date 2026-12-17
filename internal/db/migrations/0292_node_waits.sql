-- A message the person chose to run when a computer that was offline connects again. The row is the
-- person's own consent for that one message: the server sends it as the next message of the same
-- conversation, once, when the computer's tunnel answers its first health check, and only while the
-- computer, the conversation, the workspace and the account the message was placed on all still hold.
-- The text is kept only while the wait is open and is emptied when it ends.
CREATE TABLE node_waits (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id         INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    node_id         INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    workspace_id    INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    conversation_id INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    account_id      INTEGER NOT NULL,
    generation      INTEGER NOT NULL,
    entry           INTEGER NOT NULL CHECK (entry >= 0),
    content         TEXT NOT NULL,
    created_at      INTEGER NOT NULL,
    expires_at      INTEGER NOT NULL,
    state           TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'sent', 'canceled', 'expired', 'refused')),
    ended_at        INTEGER,
    reason          TEXT NOT NULL DEFAULT '',
    CHECK (expires_at > created_at),
    CHECK ((state = 'open') = (ended_at IS NULL)),
    CHECK (state = 'open' OR content = '')
) STRICT;

CREATE UNIQUE INDEX node_waits_open_entry ON node_waits (conversation_id, entry) WHERE state = 'open';
CREATE INDEX node_waits_node ON node_waits (node_id, id) WHERE state = 'open';
CREATE INDEX node_waits_user ON node_waits (user_id, id) WHERE state = 'open';
CREATE INDEX node_waits_expiry ON node_waits (user_id, expires_at) WHERE state = 'open';

-- The addresses a computer has connected from and when it last did, kept only to tell the person
-- when it connects from one it has not used in 30 days.
CREATE TABLE node_addresses (
    node_id   INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    address   TEXT NOT NULL CHECK (length(address) BETWEEN 1 AND 255),
    last_used INTEGER NOT NULL,
    PRIMARY KEY (node_id, address)
) STRICT, WITHOUT ROWID;

-- What a computer says its grace for a lost tunnel is, in seconds (60 to 1800), read after its first health check; it is the computer's claim and only lengthens a wait the turn's own deadline ends anyway. Empty for a computer that doesn't say (10 minutes).
ALTER TABLE nodes ADD COLUMN grace_seconds INTEGER CHECK (grace_seconds IS NULL OR grace_seconds BETWEEN 60 AND 1800);
