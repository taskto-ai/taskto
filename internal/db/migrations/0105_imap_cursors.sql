ALTER TABLE integrations ADD COLUMN mailbox_revision INTEGER NOT NULL DEFAULT 1 CHECK (mailbox_revision > 0);

CREATE TABLE integration_cursors (
    integration_id INTEGER PRIMARY KEY REFERENCES integrations(id) ON DELETE CASCADE,
    uidvalidity INTEGER NOT NULL CHECK (uidvalidity BETWEEN 1 AND 4294967295),
    next_uid INTEGER NOT NULL CHECK (next_uid BETWEEN 1 AND 4294967295),
    rescan_since TEXT CHECK (rescan_since IS NULL OR length(rescan_since) = 10),
    version INTEGER NOT NULL CHECK (version > 0),
    updated_at TEXT NOT NULL
) STRICT;

CREATE TRIGGER integration_mailbox_changed AFTER UPDATE OF settings, provider, mode, disabled_at ON integrations
WHEN OLD.settings IS NOT NEW.settings OR OLD.provider IS NOT NEW.provider OR OLD.mode IS NOT NEW.mode OR OLD.disabled_at IS NOT NEW.disabled_at
BEGIN
    UPDATE integrations SET mailbox_revision = mailbox_revision + 1 WHERE id = NEW.id;
    DELETE FROM integration_cursors WHERE integration_id = NEW.id;
END;

CREATE TRIGGER integration_mailbox_secret_insert AFTER INSERT ON integration_secrets
BEGIN
    UPDATE integrations SET mailbox_revision = mailbox_revision + 1 WHERE id = NEW.integration_id;
    DELETE FROM integration_cursors WHERE integration_id = NEW.integration_id;
END;
CREATE TRIGGER integration_mailbox_secret_update AFTER UPDATE ON integration_secrets
BEGIN
    UPDATE integrations SET mailbox_revision = mailbox_revision + 1 WHERE id = NEW.integration_id;
    DELETE FROM integration_cursors WHERE integration_id = NEW.integration_id;
END;
CREATE TRIGGER integration_mailbox_secret_delete AFTER DELETE ON integration_secrets
BEGIN
    UPDATE integrations SET mailbox_revision = mailbox_revision + 1 WHERE id = OLD.integration_id;
    DELETE FROM integration_cursors WHERE integration_id = OLD.integration_id;
END;
