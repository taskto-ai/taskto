-- The record store's records and their history (docs/record-store.md). `declared` is the
-- declaration version a row was last written under; `client_key` makes a retried create of
-- one person one row. An id is never given twice, so a deleted record's history never becomes
-- another record's.
CREATE TABLE records (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    collection_id INTEGER NOT NULL REFERENCES record_collections (id) ON DELETE CASCADE,
    data          TEXT NOT NULL CHECK (json_valid(data) AND json_type(data) = 'object'),
    declared      INTEGER NOT NULL CHECK (declared >= 1),
    created_by    INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    version       INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    client_key    TEXT CHECK (client_key IS NULL OR length(CAST(client_key AS BLOB)) BETWEEN 1 AND 128)
) STRICT;

CREATE INDEX records_list ON records (collection_id, id);
CREATE INDEX records_by_creator ON records (collection_id, created_by, id);
CREATE UNIQUE INDEX records_client_key
    ON records (collection_id, created_by, client_key) WHERE client_key IS NOT NULL;

-- One row per create, update and delete. No foreign key to `records`: the history outlives a
-- delete. `created_by` is the record's creator, so a deleted record's history keeps its scope.
CREATE TABLE record_history (
    id            INTEGER PRIMARY KEY,
    record_id     INTEGER NOT NULL,
    collection_id INTEGER NOT NULL REFERENCES record_collections (id) ON DELETE CASCADE,
    op            TEXT NOT NULL CHECK (op IN ('create', 'update', 'delete')),
    data          TEXT NOT NULL CHECK (json_valid(data) AND json_type(data) = 'object'),
    version       INTEGER NOT NULL CHECK (version >= 1),
    created_by    INTEGER REFERENCES users (id) ON DELETE SET NULL,
    actor         INTEGER REFERENCES users (id) ON DELETE SET NULL,
    via           TEXT NOT NULL CHECK (via IN ('app', 'agent', 'cli', 'routine', 'api')),
    at            TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) STRICT;

CREATE INDEX record_history_by_record ON record_history (record_id, id);
CREATE INDEX record_history_by_collection ON record_history (collection_id, id);
