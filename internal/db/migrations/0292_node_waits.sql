-- A message the person chose to run when a computer that was offline connects again. The row is the
-- person's own consent for that one message: the server sends it as the next message of the same
-- conversation, once, when the computer's tunnel answers its first health check, and only while the
-- computer, the conversation, the workspace and the account the message was placed on all still hold.
-- The text is kept only while the wait is open or being sent and is emptied when it ends. A wait that
-- is being sent can no longer be canceled: the guard that passed made it so in the same transaction.
-- A wait ends when its computer is removed or its person leaves its workspace.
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
    state           TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'sending', 'sent', 'canceled', 'expired', 'refused')),
    ended_at        INTEGER,
    reason          TEXT NOT NULL DEFAULT '',
    CHECK (expires_at > created_at),
    CHECK ((state IN ('open', 'sending')) = (ended_at IS NULL)),
    CHECK (state IN ('open', 'sending') OR content = '')
) STRICT;

CREATE UNIQUE INDEX node_waits_open_entry ON node_waits (conversation_id, entry) WHERE state IN ('open', 'sending');
CREATE INDEX node_waits_node ON node_waits (node_id, id) WHERE state IN ('open', 'sending');
CREATE INDEX node_waits_user ON node_waits (user_id, id) WHERE state IN ('open', 'sending');
CREATE INDEX node_waits_expiry ON node_waits (user_id, workspace_id, expires_at) WHERE state IN ('open', 'sending');

CREATE TRIGGER node_waits_node_removed AFTER UPDATE OF removed_at ON nodes
WHEN NEW.removed_at IS NOT NULL AND OLD.removed_at IS NULL
BEGIN
    UPDATE node_waits SET state = 'canceled', content = '', ended_at = NEW.removed_at, reason = 'removed'
    WHERE node_id = NEW.id AND state IN ('open', 'sending');
END;

CREATE TRIGGER node_waits_member_left AFTER DELETE ON memberships
BEGIN
    UPDATE node_waits SET state = 'canceled', content = '', ended_at = CAST(strftime('%s', 'now') AS INTEGER) * 1000, reason = 'left'
    WHERE user_id = OLD.user_id AND workspace_id = OLD.workspace_id AND state IN ('open', 'sending');
END;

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
