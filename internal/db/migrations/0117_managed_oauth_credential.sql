-- The credential this server sends to the managed Google sign-in broker: one row for the whole
-- server, sealed with the server key and bound to the broker's origin it was set for, so a
-- row set for one broker is never read for another.
CREATE TABLE managed_oauth_credential (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    broker_origin TEXT NOT NULL CHECK (broker_origin <> ''),
    sealed BLOB NOT NULL CHECK (length(sealed) > 0),
    updated_at TEXT NOT NULL
);
