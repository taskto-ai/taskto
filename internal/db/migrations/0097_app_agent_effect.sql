-- The run_agent effect of an app (internal/apps effects.go, agentturn.go).
--
-- An app's insert or update action may ask the agent to work on the record: its outbox entry is a
-- row of app_effects like the other kinds', so the table's kind CHECK has to admit run_agent.
-- SQLite can't change a CHECK in place, so the table is rebuilt, as 0054 did.
--
-- Unlike then, integration_refs.effect_id refers to app_effects (ON DELETE SET NULL), and dropping
-- the old table runs that action on every row that refers to it. The links are set aside in a
-- temporary table first and put back after the rename; the rows keep their numbers, so each one
-- finds its entry again.
--
-- The entries' numbers are never given again after a row is cleaned up (cards, documents, payment
-- links and conversations remember which entry made them), so the old sequence is carried over.
CREATE TEMP TABLE integration_refs_entries AS SELECT id, effect_id FROM integration_refs WHERE effect_id IS NOT NULL;

CREATE TABLE app_effects_new (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    app_id         INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    operation_id   INTEGER NOT NULL REFERENCES app_operations (id) ON DELETE CASCADE,
    position       INTEGER NOT NULL CHECK (position >= 0),
    name           TEXT NOT NULL DEFAULT '',
    kind           TEXT NOT NULL CHECK (kind IN ('create_card', 'update_card', 'create_document', 'open_route', 'create_payment_link', 'run_agent')),
    record_id      INTEGER NOT NULL REFERENCES app_rows (id) ON DELETE CASCADE,
    record_revision INTEGER NOT NULL,
    user_id        INTEGER REFERENCES users (id) ON DELETE SET NULL,
    acted_by_agent INTEGER NOT NULL DEFAULT 0 CHECK (acted_by_agent IN (0, 1)),
    acted_via      TEXT,
    action_kind    TEXT NOT NULL CHECK (action_kind IN ('insert', 'update')),
    payload        TEXT NOT NULL CHECK (json_valid(payload) AND json_type(payload) = 'object'),
    state          TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'running', 'done', 'failed')),
    attempts       INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    lease          INTEGER NOT NULL DEFAULT 0 CHECK (lease >= 0),
    next_attempt_at TEXT NOT NULL,
    lease_until    TEXT,
    error_code     TEXT,
    error_params   TEXT CHECK (error_params IS NULL OR json_valid(error_params)),
    result         TEXT CHECK (result IS NULL OR (json_valid(result) AND json_type(result) = 'object')),
    created_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    done_at        TEXT,
    UNIQUE (operation_id, position)
) STRICT;

INSERT INTO app_effects_new (id, app_id, operation_id, position, name, kind, record_id, record_revision, user_id,
        acted_by_agent, acted_via, action_kind, payload, state, attempts, lease, next_attempt_at, lease_until,
        error_code, error_params, result, created_at, updated_at, done_at)
    SELECT id, app_id, operation_id, position, name, kind, record_id, record_revision, user_id,
        acted_by_agent, acted_via, action_kind, payload, state, attempts, lease, next_attempt_at, lease_until,
        error_code, error_params, result, created_at, updated_at, done_at
    FROM app_effects;

DELETE FROM sqlite_sequence WHERE name = 'app_effects_new';
INSERT INTO sqlite_sequence (name, seq) SELECT 'app_effects_new', seq FROM sqlite_sequence WHERE name = 'app_effects';

DROP TABLE app_effects;
ALTER TABLE app_effects_new RENAME TO app_effects;

CREATE INDEX app_effects_due ON app_effects (next_attempt_at) WHERE state IN ('pending', 'running');
CREATE INDEX app_effects_by_app ON app_effects (app_id, id DESC);
CREATE INDEX app_effects_by_record ON app_effects (record_id, id);

UPDATE integration_refs SET effect_id = (SELECT k.effect_id FROM integration_refs_entries k WHERE k.id = integration_refs.id)
    WHERE id IN (SELECT id FROM integration_refs_entries);
DROP TABLE integration_refs_entries;

-- One row per run_agent entry that was admitted to start a turn: written, in the transaction that
-- checks the entry's lease, the person's access and consent and the limits, before anything is sent
-- to the runtime ('starting'), then given the conversation and the submission ('started').
--
-- The entry's number is the key, so an entry that runs again after a crash finds its row and never
-- makes a second turn (the conversation is also keyed by the entry, in the conversations table).
-- provider and model_id are the consent's, as read when the entry was admitted: a retry whose
-- consent names another model starts nothing.
--
-- The rows are also the count of a person's turns over the last 24 hours and of those in flight, so
-- they are kept by the person and the time, and go with the app and the account. 'done' and 'failed'
-- are for what settles a turn (the writeback of its reply); nothing in this table's writer sets them.
CREATE TABLE app_agent_turns (
    effect_id       INTEGER PRIMARY KEY,
    app_id          INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    record_id       INTEGER NOT NULL,
    user_id         INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    provider        TEXT NOT NULL CHECK (length(provider) BETWEEN 1 AND 100),
    model_id        TEXT NOT NULL CHECK (length(model_id) BETWEEN 1 AND 200),
    conversation_id INTEGER,
    submission_id   INTEGER,
    state           TEXT NOT NULL CHECK (state IN ('starting', 'started', 'done', 'failed')),
    created_at      TEXT NOT NULL,
    finished_at     TEXT,
    CHECK (state <> 'starting' OR (conversation_id IS NULL AND submission_id IS NULL)),
    CHECK (state <> 'started' OR (conversation_id IS NOT NULL AND submission_id IS NOT NULL))
) STRICT;

CREATE INDEX app_agent_turns_by_user ON app_agent_turns (user_id, created_at);
CREATE INDEX app_agent_turns_by_app ON app_agent_turns (app_id);
