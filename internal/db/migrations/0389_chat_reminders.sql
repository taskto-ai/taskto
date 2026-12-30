CREATE INDEX scheduled_chat_reminders ON scheduled_jobs(dedupe_key) WHERE kind = 'conversation.reminder';

CREATE TRIGGER drop_reminders_on_unshare AFTER DELETE ON conversation_members BEGIN
    DELETE FROM scheduled_jobs WHERE kind='conversation.reminder' AND user_id=OLD.user_id AND dedupe_key=CAST(OLD.conversation_id AS TEXT);
END;
CREATE TRIGGER drop_reminders_on_trash AFTER UPDATE OF trashed_at ON conversations WHEN NEW.trashed_at IS NOT NULL BEGIN
    DELETE FROM scheduled_jobs WHERE kind='conversation.reminder' AND dedupe_key=CAST(NEW.id AS TEXT);
END;
CREATE TRIGGER drop_reminders_on_delete AFTER DELETE ON conversations BEGIN
    DELETE FROM scheduled_jobs WHERE kind='conversation.reminder' AND dedupe_key=CAST(OLD.id AS TEXT);
END;
CREATE TRIGGER drop_reminders_on_disable AFTER UPDATE OF disabled_at ON users WHEN NEW.disabled_at IS NOT NULL BEGIN
    DELETE FROM scheduled_jobs WHERE kind='conversation.reminder' AND
        (user_id=NEW.id OR dedupe_key IN (SELECT CAST(id AS TEXT) FROM conversations WHERE owner_id=NEW.id));
END;
CREATE TRIGGER drop_reminders_on_owner_departure AFTER DELETE ON memberships BEGIN
    DELETE FROM scheduled_jobs WHERE kind='conversation.reminder' AND workspace_id=OLD.workspace_id
        AND dedupe_key IN (SELECT CAST(id AS TEXT) FROM conversations WHERE owner_id=OLD.user_id AND workspace_id=OLD.workspace_id);
END;
