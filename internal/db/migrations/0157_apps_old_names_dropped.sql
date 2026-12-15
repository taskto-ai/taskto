-- From this release on, the apps read and write their records only through the record
-- store (internal/recordstore), so the views that kept the old names (app_rows,
-- app_row_history, with their INSTEAD OF triggers) go, and so does the counter of the ids
-- the apps gave (app_row_ids), with the two triggers 0153 added to keep it in step with
-- the store's. The store's counter, kept by AUTOINCREMENT, never gives an id again.
-- app_rows_moved and app_row_history_moved, the copies 0155 froze, stay one more release
-- so a rollback still has them. The two search triggers that queued an app's records by
-- the old name when the app is released or archived read the store instead.
--
-- An app's history was never rewritten (app_row_history's triggers, 0023, 0049, 0102,
-- 0108): its entries in record_history keep that rule. Only what a deleted account or
-- publication does is allowed, clearing its column; the history is still deleted with its
-- record by the retention sweep and the cap on revisions. Likewise an app's record never
-- leaves its app's collection and its version never goes back (app_rows_fixed_app,
-- app_rows_revision_forward).

DROP TRIGGER search_apps_released;
DROP TRIGGER search_apps_archived;
DROP TRIGGER records_ids_beside_apps;
DROP TRIGGER app_rows_ids_beside_records;
DROP VIEW app_rows;
DROP VIEW app_row_history;
DROP TABLE app_row_ids;

CREATE TRIGGER search_apps_released
AFTER UPDATE OF live_release ON apps
WHEN NEW.live_release IS NOT OLD.live_release
BEGIN
    INSERT OR IGNORE INTO search_record_queue (row_id)
    SELECT r.id FROM records r JOIN record_collections c ON c.id = r.collection_id
     WHERE c.app_id = NEW.id AND c.name = 'records';
END;

CREATE TRIGGER search_apps_archived
AFTER UPDATE OF archived_at ON apps
WHEN (NEW.archived_at IS NULL) IS NOT (OLD.archived_at IS NULL)
BEGIN
    INSERT OR IGNORE INTO search_record_queue (row_id)
    SELECT r.id FROM records r JOIN record_collections c ON c.id = r.collection_id
     WHERE c.app_id = NEW.id AND c.name = 'records';
END;

CREATE TRIGGER record_history_apps_immutable
BEFORE UPDATE OF id, record_id, collection_id, op, data, version, via, at, token, action, system, effect, synthetic
ON record_history
WHEN EXISTS (SELECT 1 FROM record_collections c WHERE c.id = OLD.collection_id AND c.app_id IS NOT NULL AND c.name = 'records')
BEGIN
    SELECT RAISE(ABORT, 'an app''s record history is never rewritten');
END;

CREATE TRIGGER record_history_apps_people
BEFORE UPDATE OF created_by, actor ON record_history
WHEN ((NEW.created_by IS NOT NULL AND NEW.created_by IS NOT OLD.created_by)
   OR (NEW.actor IS NOT NULL AND NEW.actor IS NOT OLD.actor))
 AND EXISTS (SELECT 1 FROM record_collections c WHERE c.id = OLD.collection_id AND c.app_id IS NOT NULL AND c.name = 'records')
BEGIN
    SELECT RAISE(ABORT, 'an app''s record history is never rewritten');
END;

CREATE TRIGGER record_history_apps_publication
BEFORE UPDATE OF publication ON record_history
WHEN (NEW.publication IS NOT NULL OR OLD.publication IS NULL
      OR EXISTS (SELECT 1 FROM publications WHERE id = OLD.publication))
 AND EXISTS (SELECT 1 FROM record_collections c WHERE c.id = OLD.collection_id AND c.app_id IS NOT NULL AND c.name = 'records')
BEGIN
    SELECT RAISE(ABORT, 'an app''s record history is never rewritten');
END;

CREATE TRIGGER records_apps_fixed_collection
BEFORE UPDATE OF collection_id ON records
WHEN NEW.collection_id IS NOT OLD.collection_id
 AND EXISTS (SELECT 1 FROM record_collections c
              WHERE c.id IN (OLD.collection_id, NEW.collection_id) AND c.app_id IS NOT NULL AND c.name = 'records')
BEGIN
    SELECT RAISE(ABORT, 'an app''s record stays in its app');
END;

CREATE TRIGGER records_apps_version_forward
BEFORE UPDATE OF version ON records
WHEN NEW.version < OLD.version
 AND EXISTS (SELECT 1 FROM record_collections c WHERE c.id = OLD.collection_id AND c.app_id IS NOT NULL AND c.name = 'records')
BEGIN
    SELECT RAISE(ABORT, 'an app''s record version cannot go back');
END;
