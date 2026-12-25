-- Whether mail came before or after an app's approval (internal/integrations, messages_poll.go and
-- messages.go; internal/apps, integration_messages.go; docs/integrations.md, "Where reading starts").
-- Comparing times alone goes wrong when this server's clock is corrected, so the order is kept as
-- numbers: each integration numbers the approvals it is given, one after another.
--
-- mail_approvals is the number of the integration's newest approval, 0 when it had none. It never
-- goes down.
ALTER TABLE integrations ADD COLUMN mail_approvals INTEGER NOT NULL DEFAULT 0 CHECK (mail_approvals >= 0);

-- The approval's own number, or the lower one of the release whose contract it replaced (as with
-- covers_since). NULL until it is approved.
ALTER TABLE app_integration_approvals ADD COLUMN mail_approval INTEGER CHECK (mail_approval IS NULL OR mail_approval > 0);

-- The newest approval there was when the last poll that read to the mailbox's end began. Mail read
-- after that poll came in after every approval up to this one. NULL until there is one, and again when
-- the UIDs start over. It replaces caught_up_at, the time of that poll.
ALTER TABLE integration_cursors ADD COLUMN caught_up_approval INTEGER CHECK (caught_up_approval IS NULL OR caught_up_approval >= 0);

-- For a polled message: the cursor's caught_up_approval when it was read (0 for none), whose apps get
-- the message whatever its date, and the newest approval when it was stored, after which no app gets
-- it. arrived_at decides for the approvals in between. NULL for a message of a webhook, and for one
-- stored before this migration, for which arrived_at alone decides.
ALTER TABLE integration_messages ADD COLUMN covered_approval INTEGER;
ALTER TABLE integration_messages ADD COLUMN newest_approval INTEGER;

-- What the times say today: 1 for an approval that the last full poll covers, 2 for a later one.
UPDATE integrations SET mail_approvals = 2 WHERE provider = 'email_imap';
UPDATE integration_cursors SET caught_up_approval = 1 WHERE caught_up_at IS NOT NULL;
UPDATE app_integration_approvals SET mail_approval = CASE
    WHEN min(decided_at, coalesce(covers_since, decided_at)) <= (SELECT c.caught_up_at FROM integration_cursors c
        WHERE c.integration_id = app_integration_approvals.integration_id) THEN 1 ELSE 2 END
WHERE status = 'approved' AND kind = 'messages';

ALTER TABLE integration_cursors DROP COLUMN caught_up_at;
