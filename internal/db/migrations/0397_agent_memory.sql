-- What the agent remembers of one person in one workspace (docs/agent-memory.md): short notes the
-- person approved word for word. Everything hangs off the membership, so leaving the workspace, or
-- the account's purge, removes it. No row in memory_settings means off.
CREATE TABLE memory_settings (
    workspace_id INTEGER NOT NULL,
    user_id      INTEGER NOT NULL,
    enabled      INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    updated_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (workspace_id, user_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES memberships (workspace_id, user_id) ON DELETE CASCADE
) STRICT;

-- Only approved text is ever in this table; what the agent proposes is in memory_proposals. A note
-- for one saved agent goes with that agent, and never becomes a note for every chat.
CREATE TABLE memory_notes (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id     INTEGER NOT NULL,
    user_id          INTEGER NOT NULL,
    agent_profile_id INTEGER REFERENCES agent_profiles (id) ON DELETE CASCADE,
    conversation_id  INTEGER REFERENCES conversations (id) ON DELETE SET NULL,
    text             TEXT NOT NULL CHECK (length(text) BETWEEN 1 AND 500),
    version          INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    FOREIGN KEY (workspace_id, user_id) REFERENCES memberships (workspace_id, user_id) ON DELETE CASCADE
) STRICT;

CREATE INDEX memory_notes_by_person ON memory_notes (workspace_id, user_id, id);
CREATE INDEX memory_notes_by_agent ON memory_notes (agent_profile_id) WHERE agent_profile_id IS NOT NULL;
CREATE INDEX memory_notes_by_conversation ON memory_notes (conversation_id) WHERE conversation_id IS NOT NULL;

CREATE TRIGGER memory_notes_fixed_owner BEFORE UPDATE OF workspace_id, user_id, agent_profile_id ON memory_notes
WHEN NEW.workspace_id IS NOT OLD.workspace_id OR NEW.user_id IS NOT OLD.user_id OR NEW.agent_profile_id IS NOT OLD.agent_profile_id
BEGIN
    SELECT RAISE(ABORT, 'a note keeps its person and its agent');
END;

CREATE TRIGGER memory_notes_text_has_a_version BEFORE UPDATE OF text ON memory_notes
WHEN NEW.text IS NOT OLD.text AND NEW.version <= OLD.version
BEGIN
    SELECT RAISE(ABORT, 'a changed note is a new version');
END;

-- A proposal's text never changes, and is gone once the person answered. It keeps the saved agent it
-- was offered for: when that agent goes, the waiting proposal goes too, and never becomes one for
-- every chat.
CREATE TABLE memory_proposals (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id     INTEGER NOT NULL,
    user_id          INTEGER NOT NULL,
    conversation_id  INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    agent_profile_id INTEGER REFERENCES agent_profiles (id) ON DELETE SET NULL,
    state            TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'approved', 'refused')),
    text             TEXT CHECK (text IS NULL OR length(text) BETWEEN 1 AND 500),
    note_id          INTEGER REFERENCES memory_notes (id) ON DELETE SET NULL,
    created_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    FOREIGN KEY (workspace_id, user_id) REFERENCES memberships (workspace_id, user_id) ON DELETE CASCADE,
    CHECK ((state = 'pending') = (text IS NOT NULL)),
    CHECK (note_id IS NULL OR state = 'approved')
) STRICT;

CREATE INDEX memory_proposals_by_person ON memory_proposals (workspace_id, user_id) WHERE state = 'pending';
CREATE INDEX memory_proposals_by_conversation ON memory_proposals (conversation_id);
CREATE INDEX memory_proposals_by_agent ON memory_proposals (agent_profile_id) WHERE agent_profile_id IS NOT NULL;
CREATE INDEX memory_proposals_by_note ON memory_proposals (note_id) WHERE note_id IS NOT NULL;

CREATE TRIGGER memory_proposals_fixed_text BEFORE UPDATE OF text, state ON memory_proposals
WHEN OLD.state <> 'pending' OR (NEW.text IS NOT NULL AND NEW.text IS NOT OLD.text)
BEGIN
    SELECT RAISE(ABORT, 'a proposal is answered once and its text never changes');
END;

CREATE TRIGGER memory_proposals_fixed_owner BEFORE UPDATE OF workspace_id, user_id, conversation_id, agent_profile_id ON memory_proposals
WHEN NEW.workspace_id IS NOT OLD.workspace_id OR NEW.user_id IS NOT OLD.user_id OR NEW.conversation_id IS NOT OLD.conversation_id
    OR (NEW.agent_profile_id IS NOT OLD.agent_profile_id AND (OLD.state = 'pending' OR NEW.agent_profile_id IS NOT NULL))
BEGIN
    SELECT RAISE(ABORT, 'a proposal keeps its person, its chat and its agent');
END;

CREATE TRIGGER memory_proposals_end_with_the_agent BEFORE DELETE ON agent_profiles
BEGIN
    DELETE FROM memory_proposals WHERE agent_profile_id = OLD.id AND state = 'pending';
END;

-- The notes a chat started with. A note is still sent with the chat's messages only while it exists
-- in this version; deleting it empties the copy.
CREATE TABLE conversation_memory_notes (
    conversation_id INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    position        INTEGER NOT NULL CHECK (position >= 0),
    note_id         INTEGER REFERENCES memory_notes (id) ON DELETE SET NULL,
    note_version    INTEGER NOT NULL,
    text            TEXT,
    PRIMARY KEY (conversation_id, position)
) STRICT;

CREATE INDEX conversation_memory_notes_by_note ON conversation_memory_notes (note_id) WHERE note_id IS NOT NULL;

CREATE TRIGGER memory_notes_deleted BEFORE DELETE ON memory_notes
BEGIN
    UPDATE conversation_memory_notes SET text = NULL, note_id = NULL WHERE note_id = OLD.id;
END;

-- memory_ok is set only on a chat the person starts themselves; every other chat, and every chat
-- from before this migration, has none. memory_taken is set by the first message.
ALTER TABLE conversations ADD COLUMN memory_ok INTEGER NOT NULL DEFAULT 0 CHECK (memory_ok IN (0, 1));
ALTER TABLE conversations ADD COLUMN memory_taken INTEGER NOT NULL DEFAULT 0 CHECK (memory_taken IN (0, 1));

CREATE TRIGGER conversation_memory_ends_with_company AFTER INSERT ON conversation_members
BEGIN
    UPDATE conversations SET memory_ok = 0 WHERE id = NEW.conversation_id AND memory_ok = 1;
    DELETE FROM memory_proposals WHERE conversation_id = NEW.conversation_id AND state = 'pending';
END;

CREATE TRIGGER conversation_memory_notes_owner_only BEFORE INSERT ON conversation_memory_notes
WHEN NOT EXISTS (SELECT 1 FROM conversations c JOIN memory_notes n ON n.id = NEW.note_id
    WHERE c.id = NEW.conversation_id AND c.owner_only_content = 1 AND c.memory_ok = 1
    AND n.user_id = c.owner_id AND n.workspace_id = c.workspace_id)
BEGIN
    SELECT RAISE(ABORT, 'only an owner-only chat gets its owner''s notes');
END;
