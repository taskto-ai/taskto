-- Antigravity is a personal login of the container worker's per-person Unix users (docs/antigravity.md):
-- the table's CLI check names it, and it is never a workspace's shared account or on a computer.
-- SQLite can't change a check in place, so the table is made again, as migration 0113 did, with the
-- rows that would cascade kept aside and the indexes and triggers of every later migration made again.
CREATE TEMP TABLE cli_sessions_kept AS
    SELECT conversation_id, account_id, session_id, created_at, used, skills_hash, generation FROM cli_sessions;

CREATE TEMP TABLE cli_session_history_kept AS
    SELECT conversation_id, account_id, generation, session_id FROM cli_session_history;

CREATE TEMP TABLE cli_switch_accounts_kept AS
    SELECT user_id, position, account_id FROM cli_switch_queue WHERE account_id IS NOT NULL;

CREATE TABLE cli_accounts_new (
    id                INTEGER PRIMARY KEY,
    user_id           INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    cli               TEXT NOT NULL CHECK (cli IN ('claude', 'codex', 'grok', 'opencode', 'antigravity')),
    slot              INTEGER CHECK (slot BETWEEN 1 AND 9),
    label             TEXT NOT NULL DEFAULT '' CHECK (length(label) <= 40),
    state             TEXT NOT NULL CHECK (state IN ('connected', 'reconnect')),
    auth_method       TEXT NOT NULL DEFAULT '',
    limits            TEXT,
    limits_at         TEXT,
    created_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    shared_account_id INTEGER REFERENCES cli_shared_accounts (id) ON DELETE CASCADE,
    node_id           INTEGER REFERENCES nodes (id) ON DELETE CASCADE,
    generation        INTEGER NOT NULL DEFAULT 0,
    wait_login        INTEGER NOT NULL DEFAULT 0,
    UNIQUE (user_id, cli, slot),
    CHECK (cli NOT IN ('opencode', 'antigravity') OR (slot IS NOT NULL AND shared_account_id IS NULL))
) STRICT;

INSERT INTO cli_accounts_new (id, user_id, cli, slot, label, state, auth_method, limits, limits_at, created_at, updated_at, shared_account_id, node_id, generation, wait_login)
    SELECT id, user_id, cli, slot, label, state, auth_method, limits, limits_at, created_at, updated_at, shared_account_id, node_id, generation, wait_login
    FROM cli_accounts;

-- The triggers of other tables that name cli_accounts would stop the rename, so they are made again after it.
DROP TRIGGER cli_sessions_default_generation;
DROP TRIGGER node_turns_pin;
DROP TRIGGER cli_expire_sessions;

DROP TABLE cli_accounts;
ALTER TABLE cli_accounts_new RENAME TO cli_accounts;

CREATE UNIQUE INDEX cli_accounts_shared ON cli_accounts (user_id, shared_account_id);
CREATE UNIQUE INDEX cli_accounts_generation ON cli_accounts (generation);

CREATE TRIGGER cli_accounts_give_generation AFTER INSERT ON cli_accounts
BEGIN
    UPDATE cli_account_generations SET last = last + 1, last_account_id = NEW.id;
    UPDATE cli_accounts SET generation = (SELECT last FROM cli_account_generations) WHERE id = NEW.id;
END;

CREATE TRIGGER cli_accounts_new_generation_on_move AFTER UPDATE OF node_id ON cli_accounts
WHEN NEW.node_id IS NOT OLD.node_id
BEGIN
    UPDATE cli_account_generations SET last = last + 1, last_account_id = NEW.id;
    UPDATE cli_accounts SET generation = (SELECT last FROM cli_account_generations) WHERE id = NEW.id;
END;

CREATE TRIGGER cli_accounts_fixed_generation BEFORE UPDATE OF generation ON cli_accounts
WHEN NEW.generation IS NOT OLD.generation
    AND (NEW.generation <= OLD.generation
        OR NEW.generation IS NOT (SELECT last FROM cli_account_generations)
        OR NEW.id IS NOT (SELECT last_account_id FROM cli_account_generations))
BEGIN
    SELECT RAISE(ABORT, 'an account''s generation is only given by the counter');
END;

CREATE TRIGGER cli_accounts_node_insert BEFORE INSERT ON cli_accounts
WHEN NEW.node_id IS NOT NULL AND (
    NEW.shared_account_id IS NOT NULL OR NEW.cli IN ('opencode', 'antigravity')
    OR NOT EXISTS (SELECT 1 FROM nodes WHERE id = NEW.node_id AND user_id = NEW.user_id AND confirmed_at IS NOT NULL AND removed_at IS NULL))
BEGIN
    SELECT RAISE(ABORT, 'an account on a computer must be a personal login on the owner''s own paired computer');
END;

CREATE TRIGGER cli_accounts_node_update BEFORE UPDATE OF user_id, cli, shared_account_id, node_id ON cli_accounts
WHEN NEW.node_id IS NOT NULL AND (
    NEW.shared_account_id IS NOT NULL OR NEW.cli IN ('opencode', 'antigravity')
    OR NOT EXISTS (SELECT 1 FROM nodes WHERE id = NEW.node_id AND user_id = NEW.user_id AND confirmed_at IS NOT NULL AND removed_at IS NULL))
BEGIN
    SELECT RAISE(ABORT, 'an account on a computer must be a personal login on the owner''s own paired computer');
END;

CREATE TRIGGER cli_accounts_fixed_identity BEFORE UPDATE OF user_id, cli, slot, shared_account_id ON cli_accounts
WHEN NEW.user_id IS NOT OLD.user_id OR NEW.cli IS NOT OLD.cli OR NEW.slot IS NOT OLD.slot
    OR NEW.shared_account_id IS NOT OLD.shared_account_id
BEGIN
    SELECT RAISE(ABORT, 'an account''s owner, CLI and slot never change: it is removed and made again');
END;

CREATE TRIGGER new_login_ends_wait AFTER UPDATE OF state ON cli_accounts
WHEN NEW.state <> OLD.state AND NEW.wait_login = OLD.wait_login
BEGIN
    UPDATE cli_accounts SET wait_login = wait_login + 1 WHERE id = NEW.id;
END;

CREATE TRIGGER node_turns_end_account_moved AFTER UPDATE OF node_id ON cli_accounts
WHEN NEW.node_id IS NOT OLD.node_id
BEGIN
    UPDATE node_turns SET ended_at = max(started_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000), end_kind = 'revoked'
        WHERE account_id = OLD.id AND generation = OLD.generation AND ended_at IS NULL;
END;

CREATE TRIGGER node_turns_end_account_removed AFTER DELETE ON cli_accounts
BEGIN
    UPDATE node_turns SET ended_at = max(started_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000), end_kind = 'revoked'
        WHERE account_id = OLD.id AND generation = OLD.generation AND ended_at IS NULL;
END;

CREATE TRIGGER cli_sessions_default_generation AFTER INSERT ON cli_sessions
WHEN NEW.generation = 0
BEGIN
    UPDATE cli_sessions SET generation = (SELECT generation FROM cli_accounts WHERE id = NEW.account_id)
        WHERE conversation_id = NEW.conversation_id AND account_id = NEW.account_id;
END;

CREATE TRIGGER node_turns_pin BEFORE INSERT ON node_turns
WHEN NOT EXISTS (SELECT 1 FROM cli_accounts WHERE id = NEW.account_id AND generation = NEW.generation
        AND user_id = NEW.user_id AND node_id = NEW.node_id AND cli = NEW.cli AND slot = NEW.slot)
BEGIN
    SELECT RAISE(ABORT, 'a turn runs on the account placement it was pinned to');
END;

CREATE TRIGGER cli_expire_sessions BEFORE DELETE ON conversations
WHEN OLD.trashed_at IS NOT NULL AND OLD.purge_retry_at IS NOT NULL
    AND EXISTS (SELECT 1 FROM workspaces WHERE id = OLD.workspace_id)
BEGIN
    INSERT INTO cli_expiry (conversation_id, user_id, identity, workspace_id, node_id, generation, session_id)
    SELECT DISTINCT OLD.id, u.id, u.cli_identity, OLD.workspace_id, a.node_id, a.generation, s.session_id
    FROM cli_transcripts s
    JOIN cli_accounts a ON a.id = s.account_id AND a.generation = s.generation AND a.user_id = OLD.owner_id
    JOIN users u ON u.id = OLD.owner_id
    WHERE s.conversation_id = OLD.id AND a.cli IN ('claude', 'codex') AND length(s.session_id) = 36
        AND NOT EXISTS (SELECT 1 FROM cli_transcripts other WHERE other.generation = s.generation
            AND other.session_id = s.session_id AND other.conversation_id <> OLD.id);
END;

INSERT INTO cli_sessions (conversation_id, account_id, session_id, created_at, used, skills_hash, generation)
    SELECT conversation_id, account_id, session_id, created_at, used, skills_hash, generation FROM cli_sessions_kept;

INSERT INTO cli_session_history (conversation_id, account_id, generation, session_id)
    SELECT conversation_id, account_id, generation, session_id FROM cli_session_history_kept;

INSERT INTO cli_switch_queue (user_id, position, account_id)
    SELECT user_id, position, account_id FROM cli_switch_accounts_kept;

DROP TABLE cli_sessions_kept;
DROP TABLE cli_session_history_kept;
DROP TABLE cli_switch_accounts_kept;
