-- The schema for CLI turns on a paired computer (docs/paired-computers.md). Nothing reads or writes
-- the new columns yet: an account with no node is on this server, as before.
--
-- An account's node is NULL for this server and a node's ID for that computer. It is ON DELETE
-- CASCADE and never SET NULL: NULL means "this server", so a deleted node row would turn a
-- computer's account into one on the server that the person never chose.
ALTER TABLE cli_accounts ADD COLUMN node_id INTEGER REFERENCES nodes (id) ON DELETE CASCADE;

-- An account's generation is what tells one placement of a slot from another: a number no account
-- has twice, given at insert and again whenever the node changes, so a slot deleted and made again,
-- and a move from the server to a computer and back, are all different. A turn pins it. The
-- counter is a table of its own, raised and never lowered (as a space's generation is, migration
-- 0061), so removing accounts doesn't take a value back. Existing rows get their ID.
ALTER TABLE cli_accounts ADD COLUMN generation INTEGER NOT NULL DEFAULT 0;
UPDATE cli_accounts SET generation = id;

CREATE TABLE cli_account_generations (
    last            INTEGER NOT NULL,
    last_account_id INTEGER
) STRICT;
INSERT INTO cli_account_generations (last) VALUES (coalesce((SELECT max(generation) FROM cli_accounts), 0));

CREATE UNIQUE INDEX cli_accounts_generation ON cli_accounts (generation);

CREATE TRIGGER cli_account_generations_no_lowering BEFORE UPDATE OF last ON cli_account_generations
WHEN NEW.last < OLD.last
BEGIN
    SELECT RAISE(ABORT, 'the counter of account generations is never lowered');
END;
CREATE TRIGGER cli_account_generations_keep BEFORE DELETE ON cli_account_generations
BEGIN
    SELECT RAISE(ABORT, 'the counter of account generations is never removed');
END;
CREATE TRIGGER cli_account_generations_draw BEFORE UPDATE OF last_account_id ON cli_account_generations
WHEN NEW.last <= OLD.last
BEGIN
    SELECT RAISE(ABORT, 'the account of the latest generation is only named when the counter is raised');
END;
CREATE TRIGGER cli_account_generations_one_row BEFORE INSERT ON cli_account_generations
WHEN EXISTS (SELECT 1 FROM cli_account_generations)
BEGIN
    SELECT RAISE(ABORT, 'the counter of account generations is one row, and is never replaced');
END;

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

-- Only those two triggers change a generation: to the counter's latest value, upward, and for the
-- account the counter says drew it. A number that was drawn for an account that is gone is
-- therefore never given to another one, and an insert with a generation of its own is refused if it
-- is above the counter's, and gets the next one if it is below.
CREATE TRIGGER cli_accounts_fixed_generation BEFORE UPDATE OF generation ON cli_accounts
WHEN NEW.generation IS NOT OLD.generation
    AND (NEW.generation <= OLD.generation
        OR NEW.generation IS NOT (SELECT last FROM cli_account_generations)
        OR NEW.id IS NOT (SELECT last_account_id FROM cli_account_generations))
BEGIN
    SELECT RAISE(ABORT, 'an account''s generation is only given by the counter');
END;

-- An account on a computer is a personal login of the computer's own owner, on a computer that is
-- paired and not removed, for a CLI that runs there (not OpenCode), and never a workspace's shared
-- account, whose key stays on the server. A foreign key to nodes (id, user_id) would need the
-- table rebuilt, and dropping it would take its sessions and queue entries.
CREATE TRIGGER cli_accounts_node_insert BEFORE INSERT ON cli_accounts
WHEN NEW.node_id IS NOT NULL AND (
    NEW.shared_account_id IS NOT NULL OR NEW.cli = 'opencode'
    OR NOT EXISTS (SELECT 1 FROM nodes WHERE id = NEW.node_id AND user_id = NEW.user_id AND confirmed_at IS NOT NULL AND removed_at IS NULL))
BEGIN
    SELECT RAISE(ABORT, 'an account on a computer must be a personal login on the owner''s own paired computer');
END;
CREATE TRIGGER cli_accounts_node_update BEFORE UPDATE OF user_id, cli, shared_account_id, node_id ON cli_accounts
WHEN NEW.node_id IS NOT NULL AND (
    NEW.shared_account_id IS NOT NULL OR NEW.cli = 'opencode'
    OR NOT EXISTS (SELECT 1 FROM nodes WHERE id = NEW.node_id AND user_id = NEW.user_id AND confirmed_at IS NOT NULL AND removed_at IS NULL))
BEGIN
    SELECT RAISE(ABORT, 'an account on a computer must be a personal login on the owner''s own paired computer');
END;

-- A conversation's CLI session belongs to one placement of the account. Existing sessions take the
-- account's generation, and a session the server code writes without one (until it passes the
-- turn's own) takes the account's current one.
ALTER TABLE cli_sessions ADD COLUMN generation INTEGER NOT NULL DEFAULT 0;
UPDATE cli_sessions SET generation = (SELECT generation FROM cli_accounts WHERE id = cli_sessions.account_id);

CREATE TRIGGER cli_sessions_default_generation AFTER INSERT ON cli_sessions
WHEN NEW.generation = 0
BEGIN
    UPDATE cli_sessions SET generation = (SELECT generation FROM cli_accounts WHERE id = NEW.account_id)
        WHERE conversation_id = NEW.conversation_id AND account_id = NEW.account_id;
END;

-- Everything the server may still do for a person's turn on a computer: the computer paired, not
-- removed and still the identity of its owner's account, the owner not disabled or being deleted,
-- the workspace granted to the computer and the owner still a member, and the conversation the
-- owner's own, in that workspace and not archived. Written once: the insert of a turn, the check
-- of a token and an approval ask it, and a caller adds the time (a trigger has no injected clock).
CREATE VIEW node_turn_admissible AS
SELECT n.id AS node_id, n.user_id AS user_id, g.workspace_id AS workspace_id, c.id AS conversation_id
FROM nodes n
JOIN users u ON u.id = n.user_id AND u.cli_identity = n.identity AND u.disabled_at IS NULL
JOIN node_workspaces g ON g.node_id = n.id
JOIN conversations c ON c.workspace_id = g.workspace_id AND c.owner_id = n.user_id AND c.archived_at IS NULL
WHERE n.confirmed_at IS NOT NULL AND n.removed_at IS NULL
    AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id = n.user_id);

-- What a computer runs for the server, and until when. A row is written before the start request
-- leaves, and it is the server's record: the deadline is written once, the row only ever ends
-- (never reopens) and a computer's word changes none of it. execution is the ID the computer sees:
-- the turn's ID for the first attempt, and that with ~r and the attempt for a replacement after the
-- computer's restart. The account is pinned by ID and generation, with no foreign key so that
-- removing the account or the conversation doesn't drop a turn that may still be running. The
-- turn's user is its node's (the admission checks it), so a user's deletion takes the turns with
-- the node.
CREATE TABLE node_turns (
    execution         TEXT PRIMARY KEY,
    turn_id           TEXT NOT NULL CHECK (length(turn_id) BETWEEN 1 AND 128 AND instr(turn_id, '~') = 0),
    attempt           INTEGER NOT NULL DEFAULT 1,
    node_id           INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    user_id           INTEGER NOT NULL,
    workspace_id      INTEGER NOT NULL,
    conversation_id   INTEGER NOT NULL,
    account_id        INTEGER NOT NULL,
    generation        INTEGER NOT NULL,
    cli               TEXT NOT NULL,
    slot              INTEGER NOT NULL,
    node_boot         TEXT NOT NULL DEFAULT '' CHECK (length(node_boot) <= 64),
    started_at        INTEGER NOT NULL,
    deadline_at       INTEGER NOT NULL,
    ended_at          INTEGER,
    end_kind          TEXT CHECK (end_kind IN ('done', 'stopped', 'expired', 'lost', 'revoked', 'failed_start')),
    done_status       TEXT CHECK (done_status IN ('ok', 'failed', 'login_required', 'stopped')),
    done_text         TEXT CHECK (length(done_text) <= 2048),
    start_unknown     INTEGER NOT NULL DEFAULT 0,
    stop_confirmed_at INTEGER,
    tools_nonce       TEXT NOT NULL CHECK (length(tools_nonce) BETWEEN 16 AND 128),
    tools_seq         INTEGER NOT NULL DEFAULT 1,
    UNIQUE (turn_id, attempt),
    CHECK (execution = CASE WHEN attempt = 1 THEN turn_id ELSE turn_id || '~r' || attempt END),
    CHECK ((ended_at IS NULL) = (end_kind IS NULL)),
    CHECK (ended_at IS NULL OR ended_at >= started_at),
    CHECK (ended_at IS NOT NULL OR (done_status IS NULL AND done_text IS NULL AND stop_confirmed_at IS NULL))
) STRICT;

CREATE INDEX node_turns_open ON node_turns (node_id) WHERE ended_at IS NULL;
CREATE INDEX node_turns_by_conversation ON node_turns (conversation_id, turn_id);
CREATE INDEX node_turns_to_stop ON node_turns (node_id) WHERE stop_confirmed_at IS NULL AND (end_kind IS NOT NULL AND end_kind <> 'done' OR start_unknown = 1);

-- A turn is live while the same computer and conversation are admissible. A conversation's owner
-- and workspace can't change, so a row written for them is still for them.
CREATE VIEW node_turn_live AS
SELECT t.* FROM node_turns t
JOIN node_turn_admissible a ON a.node_id = t.node_id AND a.conversation_id = t.conversation_id
WHERE t.ended_at IS NULL;

CREATE TRIGGER node_turns_admit BEFORE INSERT ON node_turns
WHEN NOT EXISTS (SELECT 1 FROM node_turn_admissible a WHERE a.node_id = NEW.node_id AND a.user_id = NEW.user_id
        AND a.workspace_id = NEW.workspace_id AND a.conversation_id = NEW.conversation_id)
BEGIN
    SELECT RAISE(ABORT, 'a turn needs a live computer, its owner, a granted workspace and the owner''s own conversation');
END;

-- An execution is written once: INSERT OR REPLACE would delete the row and put another with a
-- later deadline, which the guards on UPDATE don't see (no delete trigger fires for a replacement).
CREATE TRIGGER node_turns_no_replace BEFORE INSERT ON node_turns
WHEN EXISTS (SELECT 1 FROM node_turns WHERE execution = NEW.execution)
BEGIN
    SELECT RAISE(ABORT, 'an execution is recorded once and never replaced');
END;

CREATE TRIGGER node_turns_pin BEFORE INSERT ON node_turns
WHEN NOT EXISTS (SELECT 1 FROM cli_accounts WHERE id = NEW.account_id AND generation = NEW.generation
        AND user_id = NEW.user_id AND node_id = NEW.node_id AND cli = NEW.cli AND slot = NEW.slot)
BEGIN
    SELECT RAISE(ABORT, 'a turn runs on the account placement it was pinned to');
END;

CREATE TRIGGER node_turns_open_at_insert BEFORE INSERT ON node_turns
WHEN NEW.end_kind IS NOT NULL OR NEW.done_status IS NOT NULL OR NEW.done_text IS NOT NULL
    OR NEW.stop_confirmed_at IS NOT NULL OR NEW.start_unknown <> 0 OR NEW.tools_seq <> 1
BEGIN
    SELECT RAISE(ABORT, 'a turn is recorded open');
END;

CREATE TRIGGER node_turns_cap BEFORE INSERT ON node_turns
WHEN (SELECT count(*) FROM node_turns WHERE node_id = NEW.node_id AND ended_at IS NULL) >= 3
BEGIN
    SELECT RAISE(ABORT, 'a computer runs at most three turns at once');
END;

-- The first attempt gets between a minute and two hours (the configured value is written by the
-- code, and a trigger has no way to read it). A replacement is allowed once, for an attempt the
-- server ended as lost, in the same conversation and on the same placement of the same account (a
-- generation is one account's, so it also fixes the computer), with the original deadline.
CREATE TRIGGER node_turns_deadline BEFORE INSERT ON node_turns
WHEN CASE WHEN NEW.attempt = 1
    THEN NEW.deadline_at - NEW.started_at NOT BETWEEN 60000 AND 7200000
    ELSE NEW.attempt <> 2 OR NOT EXISTS (SELECT 1 FROM node_turns p WHERE p.turn_id = NEW.turn_id AND p.attempt = NEW.attempt - 1
        AND p.end_kind = 'lost' AND p.conversation_id = NEW.conversation_id
        AND p.generation = NEW.generation AND p.deadline_at = NEW.deadline_at)
        OR NEW.deadline_at <= NEW.started_at
    END
BEGIN
    SELECT RAISE(ABORT, 'a turn''s deadline is set once, and a replacement keeps the original');
END;

CREATE TRIGGER node_turns_fixed BEFORE UPDATE ON node_turns
WHEN NEW.execution IS NOT OLD.execution OR NEW.turn_id IS NOT OLD.turn_id OR NEW.attempt IS NOT OLD.attempt
    OR NEW.node_id IS NOT OLD.node_id OR NEW.user_id IS NOT OLD.user_id OR NEW.workspace_id IS NOT OLD.workspace_id
    OR NEW.conversation_id IS NOT OLD.conversation_id OR NEW.account_id IS NOT OLD.account_id
    OR NEW.generation IS NOT OLD.generation OR NEW.cli IS NOT OLD.cli OR NEW.slot IS NOT OLD.slot
    OR NEW.node_boot IS NOT OLD.node_boot OR NEW.started_at IS NOT OLD.started_at OR NEW.deadline_at IS NOT OLD.deadline_at
BEGIN
    SELECT RAISE(ABORT, 'a turn''s record is fixed once written; it only ends');
END;

CREATE TRIGGER node_turns_end_once BEFORE UPDATE ON node_turns
WHEN OLD.ended_at IS NOT NULL AND (NEW.ended_at IS NOT OLD.ended_at OR NEW.end_kind IS NOT OLD.end_kind
    OR NEW.done_status IS NOT OLD.done_status OR NEW.done_text IS NOT OLD.done_text)
BEGIN
    SELECT RAISE(ABORT, 'a turn ends once');
END;

CREATE TRIGGER node_turns_tools_swap BEFORE UPDATE ON node_turns
WHEN (NEW.tools_nonce IS NOT OLD.tools_nonce OR NEW.tools_seq IS NOT OLD.tools_seq)
    AND (NEW.ended_at IS NOT NULL OR NEW.tools_nonce = OLD.tools_nonce OR NEW.tools_seq <> OLD.tools_seq + 1)
BEGIN
    SELECT RAISE(ABORT, 'a token swap of an open turn takes a new nonce and the next sequence number');
END;

CREATE TRIGGER node_turns_stop_once BEFORE UPDATE ON node_turns
WHEN NEW.stop_confirmed_at IS NOT OLD.stop_confirmed_at AND OLD.stop_confirmed_at IS NOT NULL
    OR NEW.start_unknown IS NOT OLD.start_unknown AND NEW.start_unknown <> 1
BEGIN
    SELECT RAISE(ABORT, 'a stop is confirmed once, and a lost start reply is only ever noted');
END;

-- Losing the right to run ends the turns at once, in the transaction that causes it, from every path
-- (removal, revoke, a workspace left, a membership deleted, an account disabled or being deleted, a
-- conversation archived or deleted).
-- Time is the database's here; a row is never ended before it started.
CREATE TRIGGER node_turns_end_workspace_lost AFTER DELETE ON node_workspaces
BEGIN
    UPDATE node_turns SET ended_at = max(started_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000), end_kind = 'revoked'
        WHERE node_id = OLD.node_id AND workspace_id = OLD.workspace_id AND ended_at IS NULL;
END;
CREATE TRIGGER node_turns_end_node_removed AFTER UPDATE OF removed_at ON nodes
WHEN NEW.removed_at IS NOT NULL
BEGIN
    UPDATE node_turns SET ended_at = max(started_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000), end_kind = 'revoked'
        WHERE node_id = NEW.id AND ended_at IS NULL;
END;
CREATE TRIGGER node_turns_end_user_disabled AFTER UPDATE OF disabled_at ON users
WHEN NEW.disabled_at IS NOT NULL
BEGIN
    UPDATE node_turns SET ended_at = max(started_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000), end_kind = 'revoked'
        WHERE user_id = NEW.id AND ended_at IS NULL;
END;
CREATE TRIGGER node_turns_end_user_deleting AFTER INSERT ON account_deletions
BEGIN
    UPDATE node_turns SET ended_at = max(started_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000), end_kind = 'revoked'
        WHERE user_id = NEW.user_id AND ended_at IS NULL;
END;
CREATE TRIGGER node_turns_end_conversation_archived AFTER UPDATE OF archived_at ON conversations
WHEN NEW.archived_at IS NOT NULL
BEGIN
    UPDATE node_turns SET ended_at = max(started_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000), end_kind = 'revoked'
        WHERE conversation_id = NEW.id AND ended_at IS NULL;
END;
CREATE TRIGGER node_turns_end_conversation_deleted AFTER DELETE ON conversations
BEGIN
    UPDATE node_turns SET ended_at = max(started_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000), end_kind = 'revoked'
        WHERE conversation_id = OLD.id AND ended_at IS NULL;
END;
