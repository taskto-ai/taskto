-- Where the reading of a mailbox starts (internal/integrations, messages_poll.go;
-- docs/integrations.md, "Where reading starts"). An app gets the mail that arrives from its approval
-- on, and the first poll after an approval comes later than the approval: at once when all is well,
-- much later when the mail server doesn't answer. So the start is a time, not the mailbox's end at
-- that poll.
--
-- start_at is that time while the mail that waited is still being read: mail the server got before it
-- is passed over. It is NULL once the reading has caught up with the mailbox's end, and from then on
-- next_uid alone says what is new.
ALTER TABLE integration_cursors ADD COLUMN start_at TEXT CHECK (start_at IS NULL OR length(start_at) = 24);

-- When the mailbox's settings last changed, which drops its cursor: it may be another mailbox by now,
-- and an approval from before the change doesn't bring that one's old mail in. NULL when they never
-- changed. It never applies to a mailbox that is only switched off and on.
ALTER TABLE integrations ADD COLUMN mailbox_since TEXT CHECK (mailbox_since IS NULL OR length(mailbox_since) = 24);

CREATE TRIGGER integration_mailbox_restarted AFTER UPDATE OF settings, provider, mode ON integrations
WHEN NEW.provider = 'email_imap'
  AND (OLD.settings IS NOT NEW.settings OR OLD.provider IS NOT NEW.provider OR OLD.mode IS NOT NEW.mode)
BEGIN
    UPDATE integrations SET mailbox_since = NEW.updated_at WHERE id = NEW.id;
END;

-- A mailbox with no cursor today was never read, or its settings changed since: which of the two isn't
-- on record, so its last change counts as the start.
UPDATE integrations SET mailbox_since = updated_at
WHERE provider = 'email_imap' AND length(updated_at) = 24
  AND NOT EXISTS (SELECT 1 FROM integration_cursors c WHERE c.integration_id = integrations.id);
