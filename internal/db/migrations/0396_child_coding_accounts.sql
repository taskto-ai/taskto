-- The owner's choice of one personal coding agent account for one delegated message, kept on the
-- delegation it was made for. `account` is the handle with its generation (claude-2.96) and
-- `account_login` the login counter when it was chosen. The choice counts only once the delegation is
-- recorded, while account_ended is empty and the delegation has not been joined. It ends for good when
-- the owner takes it back, the login is replaced or removed, the parent is shared, or the owner leaves
-- the workspace or is disabled, and its end stops the children that use a coding agent. A delegation that
-- was joined has settled, so nothing ends its choice any more. `account_message` is the start of the
-- message and `account_at` the time of the choice, which tell the owner two choices apart.
ALTER TABLE conversation_delegations ADD COLUMN account TEXT NOT NULL DEFAULT '' CHECK (length(account) <= 64);
ALTER TABLE conversation_delegations ADD COLUMN account_login INTEGER NOT NULL DEFAULT 0;
ALTER TABLE conversation_delegations ADD COLUMN account_ended TEXT NOT NULL DEFAULT ''
    CHECK (account_ended IN ('', 'owner', 'login', 'shared', 'access'));

ALTER TABLE conversation_delegations ADD COLUMN account_message TEXT NOT NULL DEFAULT '';
ALTER TABLE conversation_delegations ADD COLUMN account_at TEXT NOT NULL DEFAULT '';

CREATE INDEX delegation_account ON conversation_delegations(account) WHERE account <> '' AND account_ended = '';

CREATE TRIGGER delegation_account_fixed BEFORE UPDATE OF account, account_login, account_ended ON conversation_delegations
WHEN OLD.account_ended <> '' AND NEW.account_ended <> OLD.account_ended
    OR OLD.account <> '' AND (NEW.account <> OLD.account OR NEW.account_login <> OLD.account_login)
BEGIN
    SELECT RAISE(ABORT, 'a delegation''s account choice cannot be changed or restored');
END;

CREATE TRIGGER delegation_account_stops AFTER UPDATE OF account_ended ON conversation_delegations
WHEN OLD.account_ended = '' AND NEW.account_ended <> ''
BEGIN
    UPDATE conversation_children SET state = 'stopping', prompt = ''
    WHERE delegation = NEW.id AND provider LIKE 'cli-%' AND state IN ('queued','starting','running');
END;

CREATE TRIGGER delegation_account_replaced
AFTER UPDATE OF generation, wait_login, state, shared_account_id, node_id, slot, user_id, cli ON cli_accounts
WHEN NEW.generation <> OLD.generation OR NEW.wait_login <> OLD.wait_login OR NEW.state <> OLD.state
    OR NEW.shared_account_id IS NOT OLD.shared_account_id OR NEW.node_id IS NOT OLD.node_id
    OR NEW.slot IS NOT OLD.slot OR NEW.user_id <> OLD.user_id OR NEW.cli <> OLD.cli
BEGIN
    UPDATE conversation_delegations SET account_ended = 'login'
    WHERE account = OLD.cli || CASE WHEN OLD.slot = 1 THEN '' ELSE '-' || OLD.slot END || '.' || OLD.generation
        AND account <> '' AND account_ended = '' AND joined = 0
        AND parent_id IN (SELECT id FROM conversations WHERE owner_id = OLD.user_id);
END;

CREATE TRIGGER delegation_account_removed AFTER DELETE ON cli_accounts
BEGIN
    UPDATE conversation_delegations SET account_ended = 'login'
    WHERE account = OLD.cli || CASE WHEN OLD.slot = 1 THEN '' ELSE '-' || OLD.slot END || '.' || OLD.generation
        AND account <> '' AND account_ended = '' AND joined = 0
        AND parent_id IN (SELECT id FROM conversations WHERE owner_id = OLD.user_id);
END;

CREATE TRIGGER delegation_account_shared AFTER INSERT ON conversation_members
BEGIN
    UPDATE conversation_delegations SET account_ended = 'shared'
    WHERE parent_id = NEW.conversation_id AND account <> '' AND account_ended = '' AND joined = 0;
END;

CREATE TRIGGER delegation_account_left AFTER DELETE ON memberships
BEGIN
    UPDATE conversation_delegations SET account_ended = 'access'
    WHERE account <> '' AND account_ended = '' AND joined = 0
        AND parent_id IN (SELECT id FROM conversations WHERE owner_id = OLD.user_id AND workspace_id = OLD.workspace_id);
END;

CREATE TRIGGER delegation_account_disabled AFTER UPDATE OF disabled_at ON users
WHEN NEW.disabled_at IS NOT NULL
BEGIN
    UPDATE conversation_delegations SET account_ended = 'access'
    WHERE account <> '' AND account_ended = '' AND joined = 0
        AND parent_id IN (SELECT id FROM conversations WHERE owner_id = NEW.id);
END;
