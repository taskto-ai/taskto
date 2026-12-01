-- Routines: a person's scheduled prompts for the agent, each run a new conversation.

CREATE TABLE routines (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    owner_id     INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title        TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    prompt       TEXT NOT NULL CHECK (length(prompt) BETWEEN 1 AND 8000),
    calendar     TEXT NOT NULL CHECK (json_valid(calendar)),
    provider     TEXT NOT NULL DEFAULT '' CHECK (length(provider) <= 200),
    model_id     TEXT NOT NULL DEFAULT '' CHECK (length(model_id) <= 200),
    notify       TEXT NOT NULL CHECK (notify IN ('always', 'on_error', 'agent')),
    paused_at    TEXT,
    created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    CHECK ((provider = '') = (model_id = ''))
) STRICT;

CREATE INDEX routines_by_owner ON routines (workspace_id, owner_id);

CREATE TRIGGER routines_owner_is_member BEFORE INSERT ON routines
WHEN NOT EXISTS (SELECT 1 FROM memberships m WHERE m.workspace_id = NEW.workspace_id AND m.user_id = NEW.owner_id)
BEGIN
    SELECT RAISE(ABORT, 'a routine belongs to a member of its workspace');
END;

CREATE TRIGGER routines_fixed_identity
BEFORE UPDATE OF workspace_id, owner_id ON routines
WHEN NEW.workspace_id IS NOT OLD.workspace_id OR NEW.owner_id IS NOT OLD.owner_id
BEGIN
    SELECT RAISE(ABORT, 'a routine never changes its workspace or owner');
END;

CREATE TRIGGER routines_membership_ended AFTER DELETE ON memberships
BEGIN
    DELETE FROM routines WHERE owner_id = OLD.user_id AND workspace_id = OLD.workspace_id;
END;

CREATE TABLE routine_runs (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    routine_id        INTEGER NOT NULL REFERENCES routines (id) ON DELETE CASCADE,
    occurrence        TEXT NOT NULL UNIQUE,
    conversation_id   INTEGER REFERENCES conversations (id) ON DELETE SET NULL,
    submission_id     INTEGER,
    state             TEXT NOT NULL CHECK (state IN ('starting', 'running', 'done', 'failed')),
    error_code        TEXT NOT NULL DEFAULT '' CHECK (length(error_code) <= 64),
    notify_requested  INTEGER NOT NULL DEFAULT 0 CHECK (notify_requested IN (0, 1)),
    note              TEXT CHECK (note IS NULL OR length(note) <= 500),
    started_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    finished_at       TEXT
) STRICT;

CREATE INDEX routine_runs_by_routine ON routine_runs (routine_id, id DESC);
