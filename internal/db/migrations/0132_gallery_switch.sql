ALTER TABLE gallery_state ADD COLUMN gallery_url TEXT NOT NULL DEFAULT '';

CREATE TABLE gallery_pending (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    url TEXT NOT NULL CHECK (length(url) BETWEEN 1 AND 2048),
    keys TEXT NOT NULL CHECK (length(keys) BETWEEN 1 AND 256),
    egress TEXT NOT NULL CHECK (length(egress) BETWEEN 1 AND 4096),
    sequence INTEGER NOT NULL CHECK (sequence >= 1),
    catalog_sha256 TEXT NOT NULL CHECK (length(catalog_sha256) = 64),
    expires_at TEXT NOT NULL,
    staged_at TEXT NOT NULL
) STRICT;
