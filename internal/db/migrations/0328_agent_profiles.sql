CREATE TABLE agent_profiles (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id     INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    scope            TEXT NOT NULL CHECK (scope IN ('user', 'space', 'workspace')),
    user_id          INTEGER REFERENCES users (id) ON DELETE CASCADE,
    space_id         INTEGER REFERENCES spaces (id) ON DELETE CASCADE,
    space_generation INTEGER,
    name             TEXT NOT NULL,
    title            TEXT NOT NULL,
    icon             TEXT NOT NULL DEFAULT '',
    description      TEXT NOT NULL,
    instructions     TEXT NOT NULL,
    skills_mode      TEXT NOT NULL DEFAULT 'all' CHECK (skills_mode IN ('all', 'selected')),
    enabled          INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_by       INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    CHECK ((scope = 'user') = (user_id IS NOT NULL)),
    CHECK ((scope = 'space') = (space_id IS NOT NULL)),
    CHECK ((scope = 'space') = (space_generation IS NOT NULL)),
    CHECK (length(name) BETWEEN 2 AND 40)
) STRICT;

CREATE UNIQUE INDEX agent_profiles_user_name ON agent_profiles (workspace_id, user_id, name) WHERE scope = 'user';
CREATE UNIQUE INDEX agent_profiles_space_name ON agent_profiles (space_id, name) WHERE scope = 'space';
CREATE UNIQUE INDEX agent_profiles_workspace_name ON agent_profiles (workspace_id, name) WHERE scope = 'workspace';
CREATE INDEX agent_profiles_by_space ON agent_profiles (space_id) WHERE scope = 'space';

CREATE TRIGGER agent_profiles_space_matches
BEFORE INSERT ON agent_profiles
WHEN NEW.scope = 'space' AND NOT EXISTS (
    SELECT 1 FROM spaces s
    WHERE s.id = NEW.space_id AND s.workspace_id = NEW.workspace_id AND s.kind = 'shared' AND s.generation = NEW.space_generation
)
BEGIN
    SELECT RAISE(ABORT, 'a space''s profile belongs to a shared space of its workspace');
END;

CREATE TRIGGER agent_profiles_user_is_member BEFORE INSERT ON agent_profiles
WHEN NEW.scope = 'user' AND NOT EXISTS (SELECT 1 FROM memberships m WHERE m.workspace_id = NEW.workspace_id AND m.user_id = NEW.user_id)
BEGIN
    SELECT RAISE(ABORT, 'a person''s own profile belongs to a member of its workspace');
END;

CREATE TRIGGER agent_profiles_fixed_identity
BEFORE UPDATE OF workspace_id, scope, user_id, space_id, space_generation ON agent_profiles
WHEN NEW.workspace_id IS NOT OLD.workspace_id OR NEW.scope IS NOT OLD.scope OR NEW.user_id IS NOT OLD.user_id
    OR NEW.space_id IS NOT OLD.space_id OR NEW.space_generation IS NOT OLD.space_generation
BEGIN
    SELECT RAISE(ABORT, 'a profile never changes its owner');
END;

CREATE TRIGGER agent_profiles_membership_ended AFTER DELETE ON memberships
BEGIN
    DELETE FROM agent_profiles WHERE scope = 'user' AND user_id = OLD.user_id AND workspace_id = OLD.workspace_id;
END;

CREATE TABLE agent_profile_skills (
    profile_id INTEGER NOT NULL REFERENCES agent_profiles (id) ON DELETE CASCADE,
    skill_id INTEGER NOT NULL REFERENCES skills (id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    UNIQUE (profile_id, position),
    PRIMARY KEY (profile_id, skill_id)
) STRICT;

CREATE INDEX agent_profile_skills_by_skill ON agent_profile_skills (skill_id);

CREATE TABLE conversation_agents (
    conversation_id INTEGER PRIMARY KEY REFERENCES conversations (id) ON DELETE CASCADE,
    profile_id      INTEGER REFERENCES agent_profiles (id) ON DELETE SET NULL,
    scope           TEXT NOT NULL CHECK (scope IN ('user', 'space', 'workspace')),
    space_id        INTEGER,
    name            TEXT NOT NULL,
    title           TEXT NOT NULL,
    icon            TEXT NOT NULL DEFAULT '',
    instructions    TEXT NOT NULL,
    skills_mode     TEXT NOT NULL CHECK (skills_mode IN ('all', 'selected')),
    skill_ids       TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(skill_ids) AND json_type(skill_ids) = 'array'),
    captured_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) STRICT;

CREATE INDEX conversation_agents_by_profile ON conversation_agents (profile_id);
