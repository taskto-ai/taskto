-- Admit reply entries while preserving the durable references and sequence across the rebuild.
CREATE TEMP TABLE integration_refs_entries AS SELECT id, effect_id FROM integration_refs WHERE effect_id IS NOT NULL;

CREATE TEMP TABLE integration_sends_entries AS SELECT id, effect_id FROM integration_sends WHERE effect_id IS NOT NULL;

CREATE TABLE app_effects_new (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    app_id         INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    operation_id   INTEGER NOT NULL REFERENCES app_operations (id) ON DELETE CASCADE,
    position       INTEGER NOT NULL CHECK (position >= 0),
    name           TEXT NOT NULL DEFAULT '',
    kind           TEXT NOT NULL CHECK (kind IN ('create_card', 'update_card', 'create_document', 'open_route', 'create_payment_link', 'run_agent', 'send_message')),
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


UPDATE integration_sends SET effect_id = (SELECT k.effect_id FROM integration_sends_entries k WHERE k.id = integration_sends.id)
    WHERE id IN (SELECT id FROM integration_sends_entries);
DROP TABLE integration_sends_entries;
