-- Whether an access token may open screens of the web app in its owner's open windows, run the
-- command palette's commands there and change settings on /mcp (open_in_app, run_app_command,
-- update_my_settings and, for a workspace admin, update_workspace_settings: docs/mcp.md). Off
-- for every token until its owner turns it on. An audit:read token and an assistant's token never
-- hold it: an insert or an update that would give one of them the switch is refused, so the
-- column never says a token has a scope it can't use.
ALTER TABLE access_tokens ADD COLUMN app_control INTEGER NOT NULL DEFAULT 0 CHECK (app_control IN (0, 1));

CREATE TRIGGER access_tokens_app_control_plain_insert
BEFORE INSERT ON access_tokens WHEN NEW.app_control = 1 AND (NEW.audit_read <> 0 OR NEW.assistant IS NOT NULL)
BEGIN
    SELECT RAISE(ABORT, 'only a plain access token opens screens and changes settings');
END;

CREATE TRIGGER access_tokens_app_control_plain_update
BEFORE UPDATE OF app_control, audit_read, assistant ON access_tokens
WHEN NEW.app_control = 1 AND (NEW.audit_read <> 0 OR NEW.assistant IS NOT NULL)
BEGIN
    SELECT RAISE(ABORT, 'only a plain access token opens screens and changes settings');
END;
