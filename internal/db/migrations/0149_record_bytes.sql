-- The bytes a collection's records and their history keep, for the storage quota
-- (docs/record-store.md#limits). Triggers keep it, so every write of `data` counts, the record
-- store's and an erasure's alike, and the quota reads one number per collection.
ALTER TABLE record_collections ADD COLUMN stored_bytes INTEGER NOT NULL DEFAULT 0;

CREATE TRIGGER records_bytes_insert AFTER INSERT ON records
BEGIN
    UPDATE record_collections SET stored_bytes = stored_bytes + length(CAST(NEW.data AS BLOB))
     WHERE id = NEW.collection_id;
END;
CREATE TRIGGER records_bytes_update AFTER UPDATE OF data ON records
BEGIN
    UPDATE record_collections
       SET stored_bytes = stored_bytes - length(CAST(OLD.data AS BLOB)) + length(CAST(NEW.data AS BLOB))
     WHERE id = NEW.collection_id;
END;
CREATE TRIGGER records_bytes_delete AFTER DELETE ON records
BEGIN
    UPDATE record_collections SET stored_bytes = stored_bytes - length(CAST(OLD.data AS BLOB))
     WHERE id = OLD.collection_id;
END;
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
