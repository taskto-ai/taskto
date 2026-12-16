ALTER TABLE cli_switching ADD COLUMN wait_for_limit INTEGER NOT NULL DEFAULT 0 CHECK (wait_for_limit IN (0, 1));
ALTER TABLE continue_attempts ADD COLUMN wait_count INTEGER NOT NULL DEFAULT 0 CHECK (wait_count BETWEEN 0 AND 5);
ALTER TABLE continue_attempts ADD COLUMN wait_account TEXT NOT NULL DEFAULT '';

CREATE TRIGGER cancel_limit_waits AFTER UPDATE OF wait_for_limit ON cli_switching
WHEN NEW.wait_for_limit = 0 BEGIN
    DELETE FROM scheduled_jobs WHERE user_id = NEW.user_id AND kind = 'conversation.limit';
END;

CREATE TRIGGER archive_cancels_limit_wait AFTER UPDATE OF archived_at, tools_held ON conversations
WHEN NEW.archived_at IS NOT NULL OR NEW.tools_held = 1 BEGIN
    DELETE FROM scheduled_jobs WHERE user_id = NEW.owner_id AND kind = 'conversation.limit' AND dedupe_key = CAST(NEW.id AS TEXT);
END;

CREATE TRIGGER delete_cancels_limit_wait AFTER DELETE ON conversations BEGIN
    DELETE FROM scheduled_jobs WHERE user_id = OLD.owner_id AND kind = 'conversation.limit' AND dedupe_key = CAST(OLD.id AS TEXT);
END;

ALTER TABLE conversations ADD COLUMN last_limit_turn TEXT NOT NULL DEFAULT '';

ALTER TABLE cli_accounts ADD COLUMN wait_login INTEGER NOT NULL DEFAULT 0;
ALTER TABLE cli_shared_accounts ADD COLUMN wait_login INTEGER NOT NULL DEFAULT 0;

CREATE TRIGGER new_login_ends_wait AFTER UPDATE OF state ON cli_accounts
WHEN NEW.state <> OLD.state AND NEW.wait_login = OLD.wait_login
BEGIN
    UPDATE cli_accounts SET wait_login = wait_login + 1 WHERE id = NEW.id;
END;

CREATE TRIGGER shared_key_ends_wait AFTER UPDATE OF api_key, base_url, model ON cli_shared_accounts
WHEN OLD.api_key IS NOT NULL AND (OLD.api_key IS NOT NEW.api_key OR OLD.base_url <> NEW.base_url OR OLD.model <> NEW.model)
BEGIN
    UPDATE cli_shared_accounts SET wait_login = wait_login + 1 WHERE id = NEW.id;
END;

CREATE TRIGGER share_cancels_limit_wait AFTER INSERT ON conversation_members BEGIN
    DELETE FROM scheduled_jobs WHERE user_id = (SELECT owner_id FROM conversations WHERE id = NEW.conversation_id) AND kind = 'conversation.limit' AND dedupe_key = CAST(NEW.conversation_id AS TEXT);
END;
