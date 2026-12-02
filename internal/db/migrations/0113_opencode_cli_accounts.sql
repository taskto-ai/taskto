-- Preserve the rows that would cascade when the personal account table is rebuilt.
CREATE TEMP TABLE cli_sessions_kept AS
    SELECT conversation_id, account_id, session_id, created_at, used, skills_hash FROM cli_sessions;

CREATE TEMP TABLE cli_switch_accounts_kept AS
    SELECT user_id, position, account_id FROM cli_switch_queue WHERE account_id IS NOT NULL;

CREATE TABLE cli_accounts_new (
    id                INTEGER PRIMARY KEY,
    user_id           INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    cli               TEXT NOT NULL CHECK (cli IN ('claude', 'codex', 'grok', 'opencode')),
    slot              INTEGER CHECK (slot BETWEEN 1 AND 9),
    label             TEXT NOT NULL DEFAULT '' CHECK (length(label) <= 40),
    state             TEXT NOT NULL CHECK (state IN ('connected', 'reconnect')),
    auth_method       TEXT NOT NULL DEFAULT '',
    limits            TEXT,
    limits_at         TEXT,
    created_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    shared_account_id INTEGER REFERENCES cli_shared_accounts (id) ON DELETE CASCADE,
    UNIQUE (user_id, cli, slot),
    CHECK (cli <> 'opencode' OR (slot IS NOT NULL AND shared_account_id IS NULL))
) STRICT;

INSERT INTO cli_accounts_new (id, user_id, cli, slot, label, state, auth_method, limits, limits_at, created_at, updated_at, shared_account_id)
    SELECT id, user_id, cli, slot, label, state, auth_method, limits, limits_at, created_at, updated_at, shared_account_id
    FROM cli_accounts;

DROP TABLE cli_accounts;
ALTER TABLE cli_accounts_new RENAME TO cli_accounts;
CREATE UNIQUE INDEX cli_accounts_shared ON cli_accounts (user_id, shared_account_id);

INSERT INTO cli_sessions (conversation_id, account_id, session_id, created_at, used, skills_hash)
    SELECT conversation_id, account_id, session_id, created_at, used, skills_hash FROM cli_sessions_kept;

INSERT INTO cli_switch_queue (user_id, position, account_id)
    SELECT user_id, position, account_id FROM cli_switch_accounts_kept;

DROP TABLE cli_sessions_kept;
DROP TABLE cli_switch_accounts_kept;
