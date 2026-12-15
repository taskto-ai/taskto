-- A record's delete is a tombstone, as an app's is (docs/record-store.md#the-five-operations):
-- the row stays, with when and by whom it was deleted, so whoever may change it can restore
-- it, until the retention sweep removes it with its history after the operator's window
-- (`app_deleted_retention`). A restore is a history entry of its own, so `record_history` is
-- rebuilt for the new operation. Its byte triggers are made after the copy, so the copied rows
-- are not counted twice, and a delete trigger is added, since the sweep and the history's cap now
-- remove history rows.
ALTER TABLE records ADD COLUMN deleted_at TEXT;
ALTER TABLE records ADD COLUMN deleted_by INTEGER REFERENCES users (id) ON DELETE SET NULL;

CREATE INDEX records_deleted ON records (deleted_at) WHERE deleted_at IS NOT NULL;

CREATE TABLE record_history_next (
    id            INTEGER PRIMARY KEY,
    record_id     INTEGER NOT NULL,
    collection_id INTEGER NOT NULL REFERENCES record_collections (id) ON DELETE CASCADE,
    op            TEXT NOT NULL CHECK (op IN ('create', 'update', 'delete', 'restore')),
    data          TEXT NOT NULL CHECK (json_valid(data) AND json_type(data) = 'object'),
    version       INTEGER NOT NULL CHECK (version >= 1),
    created_by    INTEGER REFERENCES users (id) ON DELETE SET NULL,
    actor         INTEGER REFERENCES users (id) ON DELETE SET NULL,
    via           TEXT NOT NULL CHECK (via IN ('app', 'agent', 'cli', 'routine', 'api')),
    at            TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) STRICT;

INSERT INTO record_history_next (id, record_id, collection_id, op, data, version, created_by, actor, via, at)
SELECT id, record_id, collection_id, op, data, version, created_by, actor, via, at FROM record_history;

DROP TABLE record_history;
ALTER TABLE record_history_next RENAME TO record_history;

CREATE INDEX record_history_by_record ON record_history (record_id, id);
CREATE INDEX record_history_by_collection ON record_history (collection_id, id);

CREATE TRIGGER record_history_bytes_insert AFTER INSERT ON record_history
BEGIN
    UPDATE record_collections SET stored_bytes = stored_bytes + length(CAST(NEW.data AS BLOB))
     WHERE id = NEW.collection_id;
END;
CREATE TRIGGER record_history_bytes_update AFTER UPDATE OF data ON record_history
BEGIN
    UPDATE record_collections
       SET stored_bytes = stored_bytes - length(CAST(OLD.data AS BLOB)) + length(CAST(NEW.data AS BLOB))
     WHERE id = NEW.collection_id;
END;
CREATE TRIGGER record_history_bytes_delete AFTER DELETE ON record_history
BEGIN
    UPDATE record_collections SET stored_bytes = stored_bytes - length(CAST(OLD.data AS BLOB))
     WHERE id = OLD.collection_id;
END;
