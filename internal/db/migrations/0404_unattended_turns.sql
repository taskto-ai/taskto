-- The coding CLI turns that start without their owner present. One row per work item, whatever turn id
-- it arrives under, so an item runs once: a row is kept as long as its conversation, since that is how
-- long its work can be submitted again. The row is written before anything else, and stays open until the
-- worker confirms that the turn ended. An open row with a stop_reason is a stop that is owed: from then
-- on the server authorizes nothing for it. launches is the number of the last launch the server
-- authorized, saved on the disk before the worker is told: above zero the item may have run, whatever a
-- crash leaves of the later writes, and no number is authorized a second time. identity is the
-- worker's name for the owner, so the stop can be confirmed after the account is gone. submission is a
-- hash of the inputs, the prompt and the history the row was claimed with: nothing else starts under it. It
-- has no foreign keys, so nothing that is deleted takes an owed stop with it.
CREATE TABLE unattended_turns (
    id INTEGER PRIMARY KEY,
    kind TEXT NOT NULL CHECK (length(kind) BETWEEN 1 AND 40),
    item TEXT NOT NULL CHECK (length(item) BETWEEN 1 AND 120),
    turn TEXT NOT NULL UNIQUE CHECK (length(turn) BETWEEN 1 AND 80),
    identity TEXT NOT NULL DEFAULT '',
    submission TEXT NOT NULL DEFAULT '',
    user_id INTEGER NOT NULL,
    workspace_id INTEGER NOT NULL,
    conversation_id INTEGER NOT NULL,
    cli TEXT NOT NULL,
    model TEXT NOT NULL,
    account TEXT NOT NULL,
    login INTEGER NOT NULL,
    tools INTEGER NOT NULL DEFAULT 0 CHECK (tools IN (0, 1)),
    files INTEGER NOT NULL DEFAULT 0 CHECK (files IN (0, 1)),
    state TEXT NOT NULL CHECK (state IN ('claimed', 'started', 'ended')),
    launches INTEGER NOT NULL DEFAULT 0 CHECK (launches >= 0),
    stop_reason TEXT NOT NULL DEFAULT '' CHECK (length(stop_reason) <= 120),
    created_at INTEGER NOT NULL,
    tried_at INTEGER NOT NULL DEFAULT 0,
    ended_at INTEGER,
    UNIQUE (kind, item),
    CHECK ((state = 'ended') = (ended_at IS NOT NULL))
) STRICT;

CREATE INDEX unattended_turns_open ON unattended_turns(tried_at, id) WHERE state <> 'ended';
CREATE INDEX unattended_turns_conversation ON unattended_turns(conversation_id);
CREATE INDEX unattended_turns_workspace ON unattended_turns(workspace_id);
CREATE INDEX unattended_turns_user ON unattended_turns(user_id);

CREATE TRIGGER unattended_turns_not_replaced BEFORE INSERT ON unattended_turns
WHEN EXISTS (SELECT 1 FROM unattended_turns WHERE id = NEW.id OR turn = NEW.turn OR (kind = NEW.kind AND item = NEW.item))
BEGIN
    SELECT RAISE(ABORT, 'an unattended turn is never replaced');
END;

CREATE TRIGGER unattended_turns_forward BEFORE UPDATE ON unattended_turns
WHEN OLD.state = 'ended' OR (OLD.state = 'started' AND NEW.state = 'claimed')
    OR (OLD.stop_reason <> '' AND NEW.stop_reason <> OLD.stop_reason)
    OR (OLD.stop_reason <> '' AND OLD.state = 'claimed' AND NEW.state = 'started')
    OR NEW.launches NOT IN (OLD.launches, OLD.launches + 1) OR (OLD.state = 'claimed' AND NEW.state = 'started' AND NEW.launches = 0)
    OR NEW.submission <> OLD.submission OR NEW.id <> OLD.id OR NEW.kind <> OLD.kind OR NEW.item <> OLD.item OR NEW.turn <> OLD.turn
BEGIN
    SELECT RAISE(ABORT, 'an unattended turn only moves forward');
END;

CREATE TRIGGER unattended_turns_owed BEFORE DELETE ON unattended_turns WHEN OLD.state <> 'ended'
BEGIN
    SELECT RAISE(ABORT, 'an unattended turn is kept until the worker confirms its end');
END;

CREATE TRIGGER unattended_turns_of_a_person AFTER DELETE ON users
BEGIN
    DELETE FROM unattended_turns WHERE user_id = OLD.id AND state = 'ended';
END;

CREATE TRIGGER unattended_turns_of_a_workspace AFTER DELETE ON workspaces
BEGIN
    DELETE FROM unattended_turns WHERE workspace_id = OLD.id AND state = 'ended';
END;

CREATE TRIGGER unattended_turns_of_a_conversation AFTER DELETE ON conversations
BEGIN
    DELETE FROM unattended_turns WHERE conversation_id = OLD.id AND state = 'ended';
    UPDATE unattended_turns SET stop_reason = 'not_allowed' WHERE state <> 'ended' AND stop_reason = ''
        AND conversation_id = OLD.id;
END;

-- Whatever ends the owner's access owes the stop in its own transaction, so that access that comes back
-- before anything looked doesn't bring the turn back. The workspace policy's part is Go's
-- (cliaccounts.Service.PolicySaved), and a feature ends its own work with unattended.Stop.
CREATE TRIGGER unattended_turns_conversation_ended AFTER UPDATE OF archived_at, trashed_at, tools_held ON conversations
WHEN NEW.archived_at IS NOT NULL OR NEW.trashed_at IS NOT NULL OR NEW.tools_held = 1
BEGIN
    UPDATE unattended_turns SET stop_reason = 'not_allowed' WHERE state <> 'ended' AND stop_reason = ''
        AND conversation_id = NEW.id;
END;

CREATE TRIGGER unattended_turns_conversation_shared AFTER INSERT ON conversation_members
WHEN NEW.role = 'participant'
BEGIN
    UPDATE unattended_turns SET stop_reason = 'not_allowed' WHERE state <> 'ended' AND stop_reason = ''
        AND conversation_id = NEW.conversation_id;
END;

CREATE TRIGGER unattended_turns_share_changed AFTER UPDATE OF role ON conversation_members
WHEN NEW.role = 'participant'
BEGIN
    UPDATE unattended_turns SET stop_reason = 'not_allowed' WHERE state <> 'ended' AND stop_reason = ''
        AND conversation_id = NEW.conversation_id;
END;

CREATE TRIGGER unattended_turns_owner_disabled AFTER UPDATE OF disabled_at ON users
WHEN NEW.disabled_at IS NOT NULL
BEGIN
    UPDATE unattended_turns SET stop_reason = 'not_allowed' WHERE state <> 'ended' AND stop_reason = ''
        AND user_id = NEW.id;
END;

CREATE TRIGGER unattended_turns_owner_left AFTER DELETE ON memberships
BEGIN
    UPDATE unattended_turns SET stop_reason = 'not_allowed' WHERE state <> 'ended' AND stop_reason = ''
        AND user_id = OLD.user_id AND workspace_id = OLD.workspace_id;
END;

CREATE TRIGGER unattended_turns_workspace_suspended AFTER INSERT ON workspace_deletions
WHEN NEW.state IN ('requested', 'purging')
BEGIN
    UPDATE unattended_turns SET stop_reason = 'not_allowed' WHERE state <> 'ended' AND stop_reason = ''
        AND workspace_id = NEW.workspace_id;
END;

CREATE TRIGGER unattended_turns_login_replaced AFTER UPDATE OF generation, wait_login, state, shared_account_id, node_id ON cli_accounts
WHEN NEW.generation <> OLD.generation OR NEW.wait_login <> OLD.wait_login OR NEW.state <> OLD.state
    OR NEW.shared_account_id IS NOT OLD.shared_account_id OR NEW.node_id IS NOT OLD.node_id
BEGIN
    UPDATE unattended_turns SET stop_reason = 'login_required' WHERE state <> 'ended' AND stop_reason = ''
        AND user_id = OLD.user_id AND account = OLD.cli || CASE WHEN OLD.slot = 1 THEN '' ELSE '-' || OLD.slot END || '.' || OLD.generation;
END;

CREATE TRIGGER unattended_turns_login_removed AFTER DELETE ON cli_accounts
BEGIN
    UPDATE unattended_turns SET stop_reason = 'login_required' WHERE state <> 'ended' AND stop_reason = ''
        AND user_id = OLD.user_id AND account = OLD.cli || CASE WHEN OLD.slot = 1 THEN '' ELSE '-' || OLD.slot END || '.' || OLD.generation;
END;

CREATE TRIGGER unattended_turns_member_mode_set AFTER INSERT ON cli_member_modes
WHEN NEW.mode = 'shared'
BEGIN
    UPDATE unattended_turns SET stop_reason = 'login_required' WHERE state <> 'ended' AND stop_reason = ''
        AND workspace_id = NEW.workspace_id AND user_id = NEW.user_id;
END;

CREATE TRIGGER unattended_turns_member_mode_changed AFTER UPDATE ON cli_member_modes
WHEN NEW.mode = 'shared'
BEGIN
    UPDATE unattended_turns SET stop_reason = 'login_required' WHERE state <> 'ended' AND stop_reason = ''
        AND workspace_id = NEW.workspace_id AND user_id = NEW.user_id;
END;

CREATE TRIGGER unattended_turns_member_mode_removed AFTER DELETE ON cli_member_modes
WHEN EXISTS (SELECT 1 FROM cli_workspace_modes WHERE workspace_id = OLD.workspace_id AND default_mode = 'shared')
BEGIN
    UPDATE unattended_turns SET stop_reason = 'login_required' WHERE state <> 'ended' AND stop_reason = ''
        AND workspace_id = OLD.workspace_id AND user_id = OLD.user_id;
END;

CREATE TRIGGER unattended_turns_workspace_mode_set AFTER INSERT ON cli_workspace_modes
WHEN NEW.default_mode = 'shared'
BEGIN
    UPDATE unattended_turns SET stop_reason = 'login_required' WHERE state <> 'ended' AND stop_reason = ''
        AND workspace_id = NEW.workspace_id
        AND NOT EXISTS (SELECT 1 FROM cli_member_modes m WHERE m.workspace_id = NEW.workspace_id AND m.user_id = unattended_turns.user_id);
END;

CREATE TRIGGER unattended_turns_workspace_mode_changed AFTER UPDATE ON cli_workspace_modes
WHEN NEW.default_mode = 'shared'
BEGIN
    UPDATE unattended_turns SET stop_reason = 'login_required' WHERE state <> 'ended' AND stop_reason = ''
        AND workspace_id = NEW.workspace_id
        AND NOT EXISTS (SELECT 1 FROM cli_member_modes m WHERE m.workspace_id = NEW.workspace_id AND m.user_id = unattended_turns.user_id);
END;

-- A turn with files has copies of the spaces its owner could open when it started. A person who loses one
-- of them, or the right to write in it, has every such turn of theirs in that workspace stopped, whichever
-- spaces it had. The workspace policy's part is Go's, like above, and the last check before a launch
-- reads the copies themselves (cliaccounts.Service.copiesAllowed).
CREATE TRIGGER unattended_turns_space_left AFTER DELETE ON space_members
BEGIN
    UPDATE unattended_turns SET stop_reason = 'space_lost' WHERE state <> 'ended' AND stop_reason = '' AND files = 1
        AND user_id = OLD.user_id AND workspace_id = (SELECT workspace_id FROM spaces WHERE id = OLD.space_id);
END;

CREATE TRIGGER unattended_turns_space_role_lost AFTER UPDATE OF role ON space_members
WHEN OLD.role = 'editor' AND NEW.role <> 'editor'
BEGIN
    UPDATE unattended_turns SET stop_reason = 'space_lost' WHERE state <> 'ended' AND stop_reason = '' AND files = 1
        AND user_id = NEW.user_id AND workspace_id = (SELECT workspace_id FROM spaces WHERE id = NEW.space_id);
END;

CREATE TRIGGER unattended_turns_space_archived AFTER UPDATE OF archived_at ON spaces
WHEN NEW.archived_at IS NOT NULL AND OLD.archived_at IS NULL
BEGIN
    UPDATE unattended_turns SET stop_reason = 'space_lost' WHERE state <> 'ended' AND stop_reason = '' AND files = 1
        AND workspace_id = NEW.workspace_id AND user_id IN (SELECT user_id FROM space_members WHERE space_id = NEW.id);
END;

CREATE TRIGGER unattended_turns_space_deletion_requested AFTER INSERT ON space_deletions
BEGIN
    UPDATE unattended_turns SET stop_reason = 'space_lost' WHERE state <> 'ended' AND stop_reason = '' AND files = 1
        AND workspace_id = NEW.workspace_id AND user_id IN (SELECT user_id FROM space_members WHERE space_id = NEW.space_id);
END;

CREATE TRIGGER unattended_turns_space_removed BEFORE DELETE ON spaces
BEGIN
    UPDATE unattended_turns SET stop_reason = 'space_lost' WHERE state <> 'ended' AND stop_reason = '' AND files = 1
        AND workspace_id = OLD.workspace_id
        AND (user_id = OLD.owner_id OR user_id IN (SELECT user_id FROM space_members WHERE space_id = OLD.id));
END;

-- A stop that came before its turn had a row: the claim takes it, in its own transaction, and records the
-- work as stopped. One that no claim takes goes with its conversation, since
-- a turn can be sent again after any time the server was away.
CREATE TABLE unattended_early_stops (
    turn TEXT PRIMARY KEY CHECK (length(turn) BETWEEN 1 AND 80),
    conversation_id INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    stopped_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

CREATE INDEX unattended_early_stops_conversation ON unattended_early_stops(conversation_id);

-- The worker turn a reservation is for, so a turn that is followed again after the server restarted
-- takes over the reservation it already has.
ALTER TABLE usage_budget_reservations ADD COLUMN turn TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX usage_budget_reservations_turn ON usage_budget_reservations (workspace_id, user_id, turn) WHERE turn <> '' AND unknown = 0;
