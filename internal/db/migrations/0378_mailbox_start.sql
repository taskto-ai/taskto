-- Which mail of a mailbox an app gets (internal/integrations, messages_poll.go and messages.go;
-- docs/integrations.md, "Where reading starts"): what the mailbox received from the app's approval on.
-- The poll reads a mailbox once for all of its apps, and later than the mail arrived, so each side
-- keeps its time.
--
-- caught_up_at is this server's time just before the last poll that read to the mailbox's end began.
-- Mail read after it arrived after it, whatever date the mail server gives. NULL until there is one,
-- and again when the UIDs start over. A mailbox that is read today is taken as read to its end.
ALTER TABLE integration_cursors ADD COLUMN caught_up_at TEXT CHECK (caught_up_at IS NULL OR length(caught_up_at) = 24);
UPDATE integration_cursors SET caught_up_at = updated_at WHERE length(updated_at) = 24;

-- When the mailbox got a polled message, or caught_up_at when that is later: an app approved after it
-- doesn't get the message. NULL for a message of a webhook, which goes to every app approved then.
ALTER TABLE integration_messages ADD COLUMN arrived_at TEXT CHECK (arrived_at IS NULL OR length(arrived_at) = 24);

-- From when on the app was reading this integration without a break when it began to use the contract:
-- the start of the release that this approval's contract replaced, if that one's approval stood and
-- was of the same integration. NULL when the approval itself is the start. Publishing and rolling back
-- write it (internal/apps, integration_messages.go).
ALTER TABLE app_integration_approvals ADD COLUMN covers_since TEXT CHECK (covers_since IS NULL OR length(covers_since) = 24);

-- When the integration last became another mailbox (another server, login or folder), which drops its
-- cursor: an approval from before the change doesn't bring the new one's old mail in. NULL when it
-- never did. Other settings, such as those for replies, leave the mailbox and its position as they are.
ALTER TABLE integrations ADD COLUMN mailbox_since TEXT CHECK (mailbox_since IS NULL OR length(mailbox_since) = 24);

DROP TRIGGER integration_mailbox_changed;

CREATE TRIGGER integration_mailbox_changed AFTER UPDATE OF settings, provider, mode, disabled_at ON integrations
WHEN OLD.settings IS NOT NEW.settings OR OLD.provider IS NOT NEW.provider OR OLD.mode IS NOT NEW.mode OR OLD.disabled_at IS NOT NEW.disabled_at
BEGIN
    UPDATE integrations SET mailbox_revision = mailbox_revision + 1 WHERE id = NEW.id;
END;

CREATE TRIGGER integration_mailbox_replaced AFTER UPDATE OF settings, provider ON integrations
WHEN OLD.provider IS NOT NEW.provider
  OR json_extract(OLD.settings, '$.host') IS NOT json_extract(NEW.settings, '$.host')
  OR json_extract(OLD.settings, '$.port') IS NOT json_extract(NEW.settings, '$.port')
  OR json_extract(OLD.settings, '$.username') IS NOT json_extract(NEW.settings, '$.username')
  OR json_extract(OLD.settings, '$.folder') IS NOT json_extract(NEW.settings, '$.folder')
BEGIN
    DELETE FROM integration_cursors WHERE integration_id = NEW.id;
    UPDATE integrations SET mailbox_since = NEW.updated_at WHERE id = NEW.id AND provider = 'email_imap';
END;

-- A mailbox with no cursor today was never read, or its settings changed since: which of the two isn't
-- on record, so its last change counts as the start.
UPDATE integrations SET mailbox_since = updated_at
WHERE provider = 'email_imap' AND length(updated_at) = 24
  AND NOT EXISTS (SELECT 1 FROM integration_cursors c WHERE c.integration_id = integrations.id);
