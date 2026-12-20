-- An access token with the audit:read scope may call the workspace's audit export and nothing
-- else (docs/audit.md). Only an admin makes one, and it holds no other scope.
ALTER TABLE access_tokens ADD COLUMN audit_read INTEGER NOT NULL DEFAULT 0 CHECK (audit_read IN (0, 1));

CREATE TRIGGER access_tokens_audit_read_alone_insert
BEFORE INSERT ON access_tokens WHEN NEW.audit_read = 1 AND (NEW.read_conversations <> 0 OR NEW.assistant IS NOT NULL)
BEGIN
    SELECT RAISE(ABORT, 'an audit:read token holds no other scope');
END;

CREATE TRIGGER access_tokens_audit_read_alone_update
BEFORE UPDATE OF read_conversations, assistant, audit_read ON access_tokens
WHEN NEW.audit_read = 1 AND (NEW.read_conversations <> 0 OR NEW.assistant IS NOT NULL)
BEGIN
    SELECT RAISE(ABORT, 'an audit:read token holds no other scope');
END;

CREATE TRIGGER access_tokens_audit_read_admin_insert
BEFORE INSERT ON access_tokens WHEN NEW.audit_read = 1 AND NOT EXISTS
    (SELECT 1 FROM memberships m WHERE m.workspace_id = NEW.workspace_id AND m.user_id = NEW.user_id AND m.role = 'admin')
BEGIN
    SELECT RAISE(ABORT, 'only an admin holds an audit:read token');
END;

CREATE INDEX audit_events_by_workspace_id ON audit_events (workspace_id, id);
