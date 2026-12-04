-- The time and address of a node's last live tunnel, written by the server's own keepalive.
ALTER TABLE nodes ADD COLUMN last_seen_at INTEGER;
ALTER TABLE nodes ADD COLUMN last_address TEXT;
