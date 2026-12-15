-- Who changed a record, and through what, as the apps keep it today
-- (docs/record-store.md#who-changed-a-record): each of a record's create, last update and delete
-- keeps its channel (`via`), the access token's name, the app's action, and, for the server's own
-- writes, which have no user, the system actor (`integration:<id>`), the agent effect or the
-- public form's publication. History rows keep the same, and `synthetic` marks an entry made by
-- a migration for a change it could not see.
ALTER TABLE records ADD COLUMN updated_by INTEGER REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE records ADD COLUMN created_via TEXT CHECK (created_via IN ('app', 'agent', 'cli', 'routine', 'api'));
ALTER TABLE records ADD COLUMN created_token TEXT CHECK (length(CAST(created_token AS BLOB)) BETWEEN 1 AND 512);
ALTER TABLE records ADD COLUMN created_action TEXT CHECK (length(created_action) BETWEEN 1 AND 64);
ALTER TABLE records ADD COLUMN created_system TEXT
    CHECK (created_system GLOB 'integration:[1-9]*' AND created_system NOT GLOB 'integration:*[^0-9]*');
ALTER TABLE records ADD COLUMN created_publication INTEGER REFERENCES publications (id) ON DELETE SET NULL;
ALTER TABLE records ADD COLUMN updated_via TEXT CHECK (updated_via IN ('app', 'agent', 'cli', 'routine', 'api'));
ALTER TABLE records ADD COLUMN updated_token TEXT CHECK (length(CAST(updated_token AS BLOB)) BETWEEN 1 AND 512);
ALTER TABLE records ADD COLUMN updated_action TEXT CHECK (length(updated_action) BETWEEN 1 AND 64);
ALTER TABLE records ADD COLUMN updated_system TEXT
    CHECK (updated_system GLOB 'integration:[1-9]*' AND updated_system NOT GLOB 'integration:*[^0-9]*');
ALTER TABLE records ADD COLUMN updated_effect INTEGER CHECK (updated_effect > 0);
ALTER TABLE records ADD COLUMN deleted_via TEXT CHECK (deleted_via IN ('app', 'agent', 'cli', 'routine', 'api'));
ALTER TABLE records ADD COLUMN deleted_token TEXT CHECK (length(CAST(deleted_token AS BLOB)) BETWEEN 1 AND 512);
ALTER TABLE records ADD COLUMN deleted_action TEXT CHECK (length(deleted_action) BETWEEN 1 AND 64);

ALTER TABLE record_history ADD COLUMN token TEXT CHECK (length(CAST(token AS BLOB)) BETWEEN 1 AND 512);
ALTER TABLE record_history ADD COLUMN action TEXT CHECK (length(action) BETWEEN 1 AND 64);
ALTER TABLE record_history ADD COLUMN system TEXT
    CHECK (system GLOB 'integration:[1-9]*' AND system NOT GLOB 'integration:*[^0-9]*');
ALTER TABLE record_history ADD COLUMN effect INTEGER CHECK (effect > 0);
ALTER TABLE record_history ADD COLUMN publication INTEGER REFERENCES publications (id) ON DELETE SET NULL;
ALTER TABLE record_history ADD COLUMN synthetic INTEGER NOT NULL DEFAULT 0 CHECK (synthetic IN (0, 1));

CREATE INDEX record_history_by_revision ON record_history (record_id, version);

UPDATE records SET
    created_via = (SELECT h.via FROM record_history h WHERE h.record_id = records.id AND h.op = 'create' ORDER BY h.id LIMIT 1),
    updated_via = (SELECT h.via FROM record_history h WHERE h.record_id = records.id AND h.op <> 'delete' ORDER BY h.id DESC LIMIT 1),
    updated_by = (SELECT h.actor FROM record_history h WHERE h.record_id = records.id AND h.op <> 'delete' ORDER BY h.id DESC LIMIT 1),
    deleted_via = CASE WHEN deleted_at IS NULL THEN NULL
        ELSE (SELECT h.via FROM record_history h WHERE h.record_id = records.id AND h.op = 'delete' ORDER BY h.id DESC LIMIT 1) END;
