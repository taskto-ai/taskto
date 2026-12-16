-- Widen the closed list without rebuilding the table that owns messages and shares.
DROP TRIGGER conversations_fixed_identity;
DROP TRIGGER conversations_origin_consistent;
ALTER TABLE conversations RENAME COLUMN origin_kind TO previous_kind;
ALTER TABLE conversations ADD COLUMN origin_kind TEXT
    CHECK (origin_kind IS NULL OR origin_kind IN ('app', 'routine', 'child'));
UPDATE conversations SET origin_kind = previous_kind WHERE previous_kind IS NOT NULL;
ALTER TABLE conversations DROP COLUMN previous_kind;

CREATE TRIGGER conversations_origin_consistent
BEFORE INSERT ON conversations
WHEN (NEW.origin IS NULL) != (NEW.origin_kind IS NULL)
BEGIN
    SELECT RAISE(ABORT, 'a conversation origin needs a kind');
END;

CREATE TRIGGER conversations_fixed_identity
BEFORE UPDATE OF workspace_id, owner_id, agent_id, origin, origin_kind, origin_space_id, origin_app_id, origin_routine_id ON conversations
BEGIN
    SELECT RAISE(ABORT, 'a conversation''s workspace, owner, agent conversation and origin cannot change');
END;

CREATE UNIQUE INDEX conversations_parent ON conversations (id, owner_id, workspace_id, agent_id);

CREATE TABLE conversation_children (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    parent_id INTEGER NOT NULL,
    owner_id INTEGER NOT NULL,
    workspace_id INTEGER NOT NULL,
    parent_agent INTEGER NOT NULL,
    request_key TEXT NOT NULL,
    fingerprint BLOB NOT NULL,
    space_id INTEGER NOT NULL,
    generation INTEGER NOT NULL,
    folder TEXT NOT NULL,
    title TEXT NOT NULL,
    prompt TEXT NOT NULL,
    provider TEXT NOT NULL,
    model TEXT NOT NULL,
    effort TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'queued' CHECK (state IN
        ('queued', 'starting', 'running', 'stopping', 'stopped', 'done', 'failed')),
    FOREIGN KEY (parent_id, owner_id, workspace_id, parent_agent)
        REFERENCES conversations (id, owner_id, workspace_id, agent_id) ON DELETE CASCADE,
    UNIQUE (parent_id, request_key),
    UNIQUE (parent_id, id)
) STRICT;

CREATE INDEX children_by_owner ON conversation_children (owner_id, state, workspace_id);
CREATE INDEX children_by_folder ON conversation_children (generation, state, folder);

CREATE TABLE conversation_dependencies (
    parent_id INTEGER NOT NULL,
    child_id INTEGER NOT NULL,
    prerequisite INTEGER NOT NULL CHECK (prerequisite < child_id),
    PRIMARY KEY (child_id, prerequisite),
    FOREIGN KEY (parent_id, child_id) REFERENCES conversation_children (parent_id, id) ON DELETE CASCADE,
    FOREIGN KEY (parent_id, prerequisite) REFERENCES conversation_children (parent_id, id) ON DELETE CASCADE
) STRICT;

-- Keep the server's cleanup claim until it has aborted any submitted turns.
DROP TRIGGER memberships_drop_jobs;
CREATE TRIGGER memberships_drop_jobs AFTER DELETE ON memberships
BEGIN
    DELETE FROM scheduled_jobs WHERE user_id = OLD.user_id AND workspace_id = OLD.workspace_id
        AND kind NOT IN ('account.purge', 'app.reminder-resync', 'app.reminder-catch-up', 'conversation.children');
    UPDATE conversation_children SET state = 'stopping'
        WHERE owner_id = OLD.user_id AND workspace_id = OLD.workspace_id AND state IN ('queued','starting','running');
END;

CREATE TRIGGER children_leave_space AFTER DELETE ON space_members
BEGIN
    UPDATE conversation_children SET state = 'stopping'
        WHERE owner_id = OLD.user_id AND space_id = OLD.space_id AND state IN ('queued','starting','running');
END;
