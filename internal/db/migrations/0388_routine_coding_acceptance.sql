ALTER TABLE routines ADD COLUMN cli_account TEXT NOT NULL DEFAULT '' CHECK (length(cli_account) <= 64);
ALTER TABLE routines ADD COLUMN accepted_login INTEGER;
ALTER TABLE routines ADD COLUMN accepted_by INTEGER;
ALTER TABLE routines ADD COLUMN accepted_at TEXT CHECK (
    (accepted_at IS NULL AND accepted_login IS NULL AND accepted_by IS NULL)
    OR (accepted_at IS NOT NULL AND accepted_by IS owner_id AND accepted_login IS NOT NULL
        AND accepted_login >= 0)
);

CREATE TRIGGER routines_end_acceptance_on_edit
AFTER UPDATE OF title, prompt, precheck, calendar, provider, model_id, cli_account ON routines
WHEN OLD.accepted_at IS NOT NULL AND (
    NEW.title <> OLD.title OR NEW.prompt <> OLD.prompt OR NEW.precheck <> OLD.precheck
    OR NEW.calendar <> OLD.calendar OR NEW.provider <> OLD.provider
    OR NEW.model_id <> OLD.model_id OR NEW.cli_account <> OLD.cli_account)
BEGIN
    UPDATE routines SET accepted_at=NULL, accepted_login=NULL, accepted_by=NULL WHERE id=NEW.id;
END;

CREATE TRIGGER routines_replace_login
AFTER UPDATE OF generation, wait_login, state, shared_account_id, node_id, slot, user_id, cli ON cli_accounts
WHEN NEW.generation <> OLD.generation OR NEW.wait_login <> OLD.wait_login OR NEW.state <> OLD.state
    OR NEW.shared_account_id IS NOT OLD.shared_account_id OR NEW.node_id IS NOT OLD.node_id
    OR NEW.slot IS NOT OLD.slot OR NEW.user_id <> OLD.user_id OR NEW.cli <> OLD.cli
BEGIN
    UPDATE routines SET accepted_at=NULL, accepted_login=NULL, accepted_by=NULL, version=version+1
    WHERE owner_id=OLD.user_id AND cli_account=OLD.cli || CASE WHEN OLD.slot=1 THEN '' ELSE '-' || OLD.slot END || '.' || OLD.generation;
END;

CREATE TRIGGER routines_remove_login AFTER DELETE ON cli_accounts
BEGIN
    UPDATE routines SET accepted_at=NULL, accepted_login=NULL, accepted_by=NULL, version=version+1
    WHERE owner_id=OLD.user_id AND cli_account=OLD.cli || CASE WHEN OLD.slot=1 THEN '' ELSE '-' || OLD.slot END || '.' || OLD.generation;
END;
