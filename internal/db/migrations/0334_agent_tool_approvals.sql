-- The conversation owner's questions about a call the built-in agent makes of a tool whose class an
-- admin made mandatory to approve (internal/toolapproval, docs/agent-tools.md): one row per exact
-- call of one conversation. Nothing writes it yet but the package's own tests.
CREATE TABLE agent_tool_approvals (
    id              TEXT PRIMARY KEY,
    workspace_id    INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    user_id         INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    conversation_id INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    tool            TEXT NOT NULL,
    class           TEXT NOT NULL,
    args_hash       TEXT NOT NULL,
    targets         TEXT NOT NULL,
    summary         TEXT NOT NULL,
    state           TEXT NOT NULL,
    created_at      INTEGER NOT NULL,
    expires_at      INTEGER NOT NULL,
    CHECK (length(CAST(id AS BLOB)) = 35 AND length(id) = 35 AND substr(id, 1, 3) = 'ta_' AND substr(id, 4) NOT GLOB '*[^0-9a-f]*'),
    CHECK (length(CAST(args_hash AS BLOB)) = 64 AND length(args_hash) = 64 AND args_hash NOT GLOB '*[^0-9a-f]*'),
    CHECK (length(CAST(tool AS BLOB)) BETWEEN 1 AND 64 AND length(tool) = length(CAST(tool AS BLOB)) AND tool NOT GLOB '*[^a-z0-9_]*'),
    CHECK (class IN ('write', 'destructive', 'external', 'browser', 'computer')),
    CHECK (length(CAST(targets AS BLOB)) <= 256),
    CHECK (length(CAST(summary AS BLOB)) <= 2048),
    CHECK (state IN ('pending', 'allowed', 'denied', 'used', 'expired')),
    CHECK (expires_at > created_at AND expires_at <= created_at + 1200000)
) STRICT, WITHOUT ROWID;

CREATE UNIQUE INDEX agent_tool_approvals_live_call ON agent_tool_approvals (conversation_id, args_hash, targets)
    WHERE state IN ('pending', 'allowed');
CREATE INDEX agent_tool_approvals_by_conversation ON agent_tool_approvals (user_id, conversation_id, state);
CREATE INDEX agent_tool_approvals_by_expiry ON agent_tool_approvals (expires_at);
CREATE INDEX agent_tool_approvals_by_conversation_state ON agent_tool_approvals (conversation_id, state);
CREATE INDEX agent_tool_approvals_by_workspace ON agent_tool_approvals (workspace_id);

-- A question is a new pending row of a conversation its owner can still use tools in, and takes no other row's place.
CREATE TRIGGER agent_tool_approvals_insert BEFORE INSERT ON agent_tool_approvals
WHEN NEW.state IS NOT 'pending'
    OR NOT EXISTS (SELECT 1 FROM conversations c
        WHERE c.id = NEW.conversation_id AND c.workspace_id = NEW.workspace_id AND c.owner_id = NEW.user_id
            AND c.trashed_at IS NULL AND c.archived_at IS NULL AND c.tools_held = 0
            AND NOT EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id AND cm.role = 'participant')
            AND EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
                WHERE m.workspace_id = c.workspace_id AND m.user_id = c.owner_id AND u.disabled_at IS NULL))
    OR EXISTS (SELECT 1 FROM agent_tool_approvals a WHERE a.id = NEW.id
        OR (a.conversation_id = NEW.conversation_id AND a.args_hash = NEW.args_hash AND a.targets = NEW.targets AND a.state IN ('pending', 'allowed')))
BEGIN
    SELECT RAISE(ABORT, 'a question is a new pending row of a conversation its owner can still use tools in and takes no other row''s place');
END;

-- Only the state moves, and only forward: answer, claim, expiry.
CREATE TRIGGER agent_tool_approvals_fixed BEFORE UPDATE ON agent_tool_approvals
WHEN NEW.id IS NOT OLD.id OR NEW.workspace_id IS NOT OLD.workspace_id OR NEW.user_id IS NOT OLD.user_id
    OR NEW.conversation_id IS NOT OLD.conversation_id OR NEW.tool IS NOT OLD.tool OR NEW.class IS NOT OLD.class
    OR NEW.args_hash IS NOT OLD.args_hash OR NEW.targets IS NOT OLD.targets OR NEW.summary IS NOT OLD.summary
    OR NEW.created_at IS NOT OLD.created_at OR NEW.expires_at IS NOT OLD.expires_at
    OR NOT (NEW.state IS OLD.state
        OR (OLD.state = 'pending' AND NEW.state IN ('allowed', 'denied', 'expired'))
        OR (OLD.state = 'allowed' AND NEW.state IN ('used', 'expired')))
BEGIN
    SELECT RAISE(ABORT, 'a question''s state only moves forward and nothing else of it changes');
END;

-- Whatever ends a conversation's tools ends its questions: archiving, trashing, a participant (what
-- conversations.PrincipalOf calls shared; a viewer leaves the tools alone), a disabled
-- owner or an owner who left the workspace. Deleting the conversation is the foreign key's cascade.
CREATE TRIGGER agent_tool_approvals_conversation_ended AFTER UPDATE OF archived_at, trashed_at, tools_held ON conversations
WHEN NEW.archived_at IS NOT NULL OR NEW.trashed_at IS NOT NULL OR NEW.tools_held = 1
BEGIN
    DELETE FROM agent_tool_approvals WHERE conversation_id = NEW.id;
END;

CREATE TRIGGER agent_tool_approvals_conversation_shared AFTER INSERT ON conversation_members
WHEN NEW.role = 'participant'
BEGIN
    DELETE FROM agent_tool_approvals WHERE conversation_id = NEW.conversation_id;
END;

CREATE TRIGGER agent_tool_approvals_share_changed AFTER UPDATE OF role ON conversation_members
WHEN NEW.role = 'participant'
BEGIN
    DELETE FROM agent_tool_approvals WHERE conversation_id = NEW.conversation_id;
END;

CREATE TRIGGER agent_tool_approvals_owner_disabled AFTER UPDATE OF disabled_at ON users
WHEN NEW.disabled_at IS NOT NULL
BEGIN
    DELETE FROM agent_tool_approvals WHERE user_id = NEW.id;
END;

CREATE TRIGGER agent_tool_approvals_owner_left AFTER DELETE ON memberships
BEGIN
    DELETE FROM agent_tool_approvals WHERE workspace_id = OLD.workspace_id AND user_id = OLD.user_id;
END;
