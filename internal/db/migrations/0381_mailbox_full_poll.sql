-- Only for the date of an IMAP search after a reset. Approval order is independent.
ALTER TABLE integration_cursors ADD COLUMN last_full_poll_at TEXT
    CHECK (last_full_poll_at IS NULL OR length(last_full_poll_at) = 24);

-- Older cursors kept only the last write time, which can be a partial poll.
-- Use it as an estimate only for mailboxes known to have reached the end.
UPDATE integration_cursors SET last_full_poll_at = updated_at
WHERE caught_up_approval IS NOT NULL AND length(updated_at) = 24;
