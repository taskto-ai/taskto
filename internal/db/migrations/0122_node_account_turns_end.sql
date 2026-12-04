-- A turn on a computer is pinned to one placement of one account (migration 0120). Removing the
-- account or moving it ends that placement, so its open turns end in the statement that does it, from
-- every path (disconnecting, moving, a computer's revoke, a cascade). The row stays, ended as
-- revoked, with its stop still owed; a computer's own row deleted for good takes its turns with it.
CREATE TRIGGER node_turns_end_account_removed AFTER DELETE ON cli_accounts
BEGIN
    UPDATE node_turns SET ended_at = max(started_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000), end_kind = 'revoked'
        WHERE account_id = OLD.id AND generation = OLD.generation AND ended_at IS NULL;
END;

CREATE TRIGGER node_turns_end_account_moved AFTER UPDATE OF node_id ON cli_accounts
WHEN NEW.node_id IS NOT OLD.node_id
BEGIN
    UPDATE node_turns SET ended_at = max(started_at, CAST(strftime('%s', 'now') AS INTEGER) * 1000), end_kind = 'revoked'
        WHERE account_id = OLD.id AND generation = OLD.generation AND ended_at IS NULL;
END;

-- The pin of a turn names an account's owner, CLI and slot as well as its placement, and only a
-- move takes a new generation, so those never change in place.
CREATE TRIGGER cli_accounts_fixed_identity BEFORE UPDATE OF user_id, cli, slot, shared_account_id ON cli_accounts
WHEN NEW.user_id IS NOT OLD.user_id OR NEW.cli IS NOT OLD.cli OR NEW.slot IS NOT OLD.slot
    OR NEW.shared_account_id IS NOT OLD.shared_account_id
BEGIN
    SELECT RAISE(ABORT, 'an account''s owner, CLI and slot never change: it is removed and made again');
END;
