-- From this release on, the apps read and write their records only through the record
-- store (internal/recordstore), so the views that kept the old names (app_rows,
-- app_row_history, with their INSTEAD OF triggers) go, and so does the counter of the ids
-- the apps gave (app_row_ids), with the two triggers 0153 added to keep it in step with
-- the store's. The store's counter, kept by AUTOINCREMENT, never gives an id again.
-- app_rows_moved and app_row_history_moved, the copies 0155 froze of the data from before
-- the move, stay; they are not a way back, since an earlier server refuses a database
-- with migrations it doesn't know, and the sweep purges them with their records. The two search triggers that queued an app's records by
-- the old name when the app is released or archived read the store instead.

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
