CREATE TABLE gallery_state (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    sequence INTEGER NOT NULL CHECK (sequence >= 1),
    catalog_sha256 TEXT NOT NULL CHECK (length(catalog_sha256) = 64),
    template_version INTEGER NOT NULL CHECK (template_version >= 1),
    key_id TEXT NOT NULL CHECK (length(key_id) = 16),
    published_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    fetched_at TEXT NOT NULL
) STRICT;

CREATE TABLE gallery_apps (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 40),
    version INTEGER NOT NULL CHECK (version >= 1),
    name TEXT NOT NULL,
    description TEXT NOT NULL,
    recommended_space TEXT NOT NULL CHECK (recommended_space IN ('private', 'shared')),
    categories TEXT NOT NULL,
    template TEXT NOT NULL,
    sha256 TEXT NOT NULL CHECK (length(sha256) = 64)
) STRICT, WITHOUT ROWID;
