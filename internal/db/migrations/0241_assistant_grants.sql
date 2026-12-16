ALTER TABLE access_tokens ADD COLUMN assistant TEXT
    CHECK (assistant IS NULL OR (json_valid(assistant)
        AND json_extract(assistant, '$.open') IN ('blocked', 'ask', 'automatic')));

CREATE TRIGGER memberships_block_automatic_assistants
AFTER UPDATE OF role ON memberships WHEN NEW.role <> 'admin'
BEGIN
    UPDATE access_tokens SET assistant = json_set(assistant, '$.open', 'blocked'),
        scope_revision = lower(hex(randomblob(16)))
    WHERE workspace_id = NEW.workspace_id AND user_id = NEW.user_id
        AND json_extract(assistant, '$.open') = 'automatic';
END;

ALTER TABLE routine_runs ADD COLUMN approved_version INTEGER;
