-- Only for the date of an IMAP search after a reset. Approval order is independent.
-- Leave existing rows NULL because updated_at can be the time of a partial batch.
ALTER TABLE integration_cursors ADD COLUMN last_full_poll_at TEXT
    CHECK (last_full_poll_at IS NULL OR length(last_full_poll_at) = 24);
