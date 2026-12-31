-- Mail and calendar tools in one chat (docs/agent-safety.md#mail-and-calendar). They are off until the
-- chat's owner turns them on for it.
--
-- account_tools: 'never' marks a chat its owner didn't start (a routine's, an app's, a child's, or one a
-- connected assistant started, which begins with its tools held), and it never changes again.
-- account_content: 1 once a result of one of the tools was released to the chat, an empty one too, since
-- "nothing found" also says something about the account. It never goes back to 0. From then on the agent's tools that do more than read ask the owner first.
ALTER TABLE conversations ADD COLUMN account_tools TEXT NOT NULL DEFAULT 'off'
    CHECK (account_tools IN ('off', 'on', 'never'));
ALTER TABLE conversations ADD COLUMN account_content INTEGER NOT NULL DEFAULT 0
    CHECK (account_content IN (0, 1));

UPDATE conversations SET account_tools = 'never'
    WHERE origin_kind IS NOT NULL
    OR id IN (SELECT conversation_id FROM assistant_starts WHERE conversation_id IS NOT NULL)
    OR id IN (SELECT conversation_id FROM assistant_batch_items WHERE conversation_id IS NOT NULL);

CREATE TRIGGER conversations_account_tools_not_owners
AFTER INSERT ON conversations WHEN NEW.origin_kind IS NOT NULL OR NEW.tools_held = 1
BEGIN
    UPDATE conversations SET account_tools = 'never' WHERE id = NEW.id;
END;

CREATE TRIGGER conversations_account_tools_never
BEFORE UPDATE OF account_tools ON conversations
WHEN OLD.account_tools = 'never' AND NEW.account_tools <> 'never'
BEGIN
    SELECT RAISE(ABORT, 'mail and calendar are only for a chat its owner started');
END;

CREATE TRIGGER conversations_account_tools_on
BEFORE UPDATE OF account_tools ON conversations
WHEN NEW.account_tools = 'on' AND (OLD.cli_permissions = 'allow_all' OR OLD.tools_held = 1
    OR EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = OLD.id))
BEGIN
    SELECT RAISE(ABORT, 'mail and calendar need a private chat that asks first');
END;

CREATE TRIGGER conversations_account_tools_ask
BEFORE UPDATE OF cli_permissions ON conversations
WHEN NEW.cli_permissions = 'allow_all' AND (OLD.account_tools = 'on' OR OLD.account_content = 1)
BEGIN
    SELECT RAISE(ABORT, 'a chat with mail or calendar always asks');
END;

CREATE TRIGGER conversations_account_content_stays
BEFORE UPDATE OF account_content ON conversations WHEN OLD.account_content = 1 AND NEW.account_content = 0
BEGIN
    SELECT RAISE(ABORT, 'mail or calendar text in a chat cannot be unmarked');
END;

CREATE TRIGGER conversations_account_tools_off_when_shared AFTER INSERT ON conversation_members
BEGIN
    UPDATE conversations SET account_tools = 'off' WHERE id = NEW.conversation_id AND account_tools = 'on';
END;
