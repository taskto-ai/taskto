-- Whether an access token may use the cloud file tools on /mcp (list_file_sources, search_files
-- and read_file), always through its own owner's connection (docs/mcp.md). Existing plain tokens
-- keep the tools. An audit:read token and an assistant's token never have them: the server writes
-- 0 for them. An insert that leaves the column at its default of 1 for one is turned into 0, and an
-- update that would leave 1 on one is refused, so the column never says a token has a scope it
-- can't use and a change's audit event always says what the row holds.
ALTER TABLE access_tokens ADD COLUMN file_tools INTEGER NOT NULL DEFAULT 1 CHECK (file_tools IN (0, 1));

UPDATE access_tokens SET file_tools = 0 WHERE audit_read = 1 OR assistant IS NOT NULL;

CREATE TRIGGER access_tokens_file_tools_plain_insert
AFTER INSERT ON access_tokens WHEN NEW.file_tools = 1 AND (NEW.audit_read <> 0 OR NEW.assistant IS NOT NULL)
BEGIN
    UPDATE access_tokens SET file_tools = 0 WHERE id = NEW.id;
END;

CREATE TRIGGER access_tokens_file_tools_plain_update
BEFORE UPDATE OF file_tools, audit_read, assistant ON access_tokens
WHEN NEW.file_tools = 1 AND (NEW.audit_read <> 0 OR NEW.assistant IS NOT NULL)
BEGIN
    SELECT RAISE(ABORT, 'only a plain access token holds the cloud file tools');
END;
