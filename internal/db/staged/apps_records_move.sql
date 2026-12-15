-- Moves the apps' records (app_rows, app_row_history) into the record store. This file is
-- staged: it becomes migrations/NNNN_apps_records_move.sql, with the next free number and
-- otherwise unchanged, in the change that switches the apps' reads and writes to the
-- store, so that no write lands in app_rows after its records were copied. Like every
-- migration it runs in one transaction: a check below that fails aborts it, naming the
-- check, and then nothing is moved and app_rows stays as it was.
--
-- Each app gets one collection, named records, whose declaration is the live release's
-- collection (or the draft's for an app never published), mapped as Collection.Declaration
-- in internal/apps maps it. Every record keeps its id, its revision as its version, its
-- times, people and attribution; every history entry keeps its order, revision, actor and
-- attribution. The store's id counter is left above every id the apps gave or reserved.
-- Then app_rows and app_row_history refuse every write but those of their foreign keys
-- (a deleted user, publication or app), until a later migration drops them.

CREATE TEMP TABLE apps_move_check (
    what TEXT NOT NULL,
    bad  INTEGER NOT NULL,
    CONSTRAINT ids_taken CHECK (what <> 'ids taken' OR bad = 0),
    CONSTRAINT collections_already_made CHECK (what <> 'collections already made' OR bad = 0),
    CONSTRAINT one_collection_per_app CHECK (what <> 'one collection per app' OR bad = 0),
    CONSTRAINT record_count CHECK (what <> 'record count' OR bad = 0),
    CONSTRAINT record_checksum CHECK (what <> 'record checksum' OR bad = 0),
    CONSTRAINT history_count CHECK (what <> 'history count' OR bad = 0),
    CONSTRAINT history_checksum CHECK (what <> 'history checksum' OR bad = 0),
    CONSTRAINT stored_bytes CHECK (what <> 'stored bytes' OR bad = 0)
);

INSERT INTO apps_move_check (what, bad)
SELECT 'ids taken', count(*) FROM records WHERE id IN (SELECT id FROM app_rows);

INSERT INTO apps_move_check (what, bad)
SELECT 'collections already made', count(*) FROM record_collections WHERE app_id IS NOT NULL AND name = 'records';

INSERT INTO record_collections (space_id, space_generation, app_id, name, version, declaration, created_by, created_at, updated_at)
SELECT a.space_id, s.generation, a.id, 'records', 1,
       (SELECT json_object(
                   'fields', json(coalesce(json_group_object(
                       json_extract(f.value, '$.name'),
                       json(json_patch('{}', json_object(
                           'type', CASE json_extract(f.value, '$.type')
                                       WHEN 'barcode' THEN 'string'
                                       WHEN 'choice' THEN 'string'
                                       ELSE json_extract(f.value, '$.type') END,
                           'required', CASE WHEN json_extract(f.value, '$.required') THEN json('true') END,
                           'min', CASE json_extract(f.value, '$.type')
                                      WHEN 'number' THEN CASE WHEN abs(json_extract(f.value, '$.min')) <= 9007199254740991
                                                              THEN json_extract(f.value, '$.min') END END,
                           'max', CASE json_extract(f.value, '$.type')
                                      WHEN 'number' THEN CASE WHEN abs(json_extract(f.value, '$.max')) <= 9007199254740991
                                                              THEN json_extract(f.value, '$.max') END
                                      WHEN 'string' THEN coalesce(nullif(json_extract(f.value, '$.max_length'), 0), 1000)
                                      WHEN 'barcode' THEN coalesce(nullif(json_extract(f.value, '$.max_length'), 0), 1000)
                                      WHEN 'attachment' THEN coalesce(nullif(json_extract(f.value, '$.max_files'), 0), 1) END,
                           'options', CASE json_extract(f.value, '$.type')
                                          WHEN 'choice' THEN json(json_extract(f.value, '$.options')) END
                       )))
                   ), '{}')),
                   'scope', 'all')
          FROM json_each(coalesce(
                   (SELECT r.definition FROM app_releases r WHERE r.app_id = a.id AND r.number = a.live_release),
                   a.definition), '$.collection.fields') f),
       a.created_by, a.created_at, a.updated_at
  FROM apps a
  JOIN spaces s ON s.id = a.space_id
 ORDER BY a.id;

INSERT INTO record_collection_history (collection_id, version, op, declaration, actor, at)
SELECT id, 1, 'declare', declaration, created_by, created_at
  FROM record_collections
 WHERE app_id IS NOT NULL AND name = 'records'
 ORDER BY id;

INSERT INTO records (
    id, collection_id, data, declared, version,
    created_by, created_at, updated_by, updated_at, deleted_by, deleted_at,
    created_via, created_token, created_action, created_system, created_publication,
    updated_via, updated_token, updated_action, updated_system, updated_effect,
    deleted_via, deleted_token, deleted_action)
SELECT r.id, c.id, r.data, 1, r.revision,
       r.created_by, r.created_at, r.updated_by, r.updated_at, r.deleted_by, r.deleted_at,
       CASE r.created_by_agent WHEN 1 THEN 'agent' ELSE 'app' END,
       nullif(r.created_via, ''), nullif(r.created_action, ''), r.created_system, r.created_publication,
       CASE r.updated_by_agent WHEN 1 THEN 'agent' ELSE 'app' END,
       nullif(r.updated_via, ''), nullif(r.updated_action, ''), r.updated_system, r.updated_agent_effect,
       CASE WHEN r.deleted_at IS NULL THEN NULL WHEN r.deleted_by_agent = 1 THEN 'agent' ELSE 'app' END,
       CASE WHEN r.deleted_at IS NOT NULL THEN nullif(r.deleted_via, '') END,
       CASE WHEN r.deleted_at IS NOT NULL THEN nullif(r.deleted_action, '') END
  FROM app_rows r
  JOIN record_collections c ON c.app_id = r.app_id AND c.name = 'records'
 ORDER BY r.id;

INSERT INTO record_history (
    record_id, collection_id, op, data, version, created_by, actor, via, at,
    token, action, system, effect, publication, synthetic)
SELECT h.row_id, c.id,
       CASE h.operation WHEN 'insert' THEN 'create' ELSE h.operation END,
       h.data, h.revision, r.created_by, h.actor,
       CASE h.actor_agent WHEN 1 THEN 'agent' ELSE 'app' END,
       h.at, nullif(h.actor_via, ''), nullif(h.action, ''), h.actor_system, h.actor_agent_effect,
       h.actor_publication, h.synthetic
  FROM app_row_history h
  JOIN app_rows r ON r.id = h.row_id
  JOIN record_collections c ON c.app_id = h.app_id AND c.name = 'records'
 ORDER BY h.id;

UPDATE sqlite_sequence
   SET seq = max(seq,
                 coalesce((SELECT max(id) FROM app_rows), 0),
                 coalesce((SELECT high FROM app_row_ids WHERE id = 1), 0))
 WHERE name = 'records';

INSERT INTO apps_move_check (what, bad)
SELECT 'one collection per app', count(*)
  FROM apps a
 WHERE (SELECT count(*) FROM record_collections c WHERE c.app_id = a.id AND c.name = 'records') <> 1;

INSERT INTO apps_move_check (what, bad)
SELECT 'record count', count(*)
  FROM record_collections c
 WHERE c.app_id IS NOT NULL AND c.name = 'records'
   AND (SELECT count(*) FROM records x WHERE x.collection_id = c.id)
           <> (SELECT count(*) FROM app_rows r WHERE r.app_id = c.app_id);

INSERT INTO apps_move_check (what, bad)
SELECT 'record checksum', count(*)
  FROM record_collections c
 WHERE c.app_id IS NOT NULL AND c.name = 'records'
   AND (SELECT group_concat(x.id || ':' || x.version || ':' || x.data, char(30))
          FROM (SELECT id, version, data FROM records WHERE collection_id = c.id ORDER BY id) x)
           IS NOT (SELECT group_concat(r.id || ':' || r.revision || ':' || r.data, char(30))
          FROM (SELECT id, revision, data FROM app_rows WHERE app_id = c.app_id ORDER BY id) r);

INSERT INTO apps_move_check (what, bad)
SELECT 'history count', count(*)
  FROM record_collections c
 WHERE c.app_id IS NOT NULL AND c.name = 'records'
   AND (SELECT count(*) FROM record_history x WHERE x.collection_id = c.id)
           <> (SELECT count(*) FROM app_row_history h WHERE h.app_id = c.app_id);

INSERT INTO apps_move_check (what, bad)
SELECT 'history checksum', count(*)
  FROM record_collections c
 WHERE c.app_id IS NOT NULL AND c.name = 'records'
   AND (SELECT group_concat(x.record_id || ':' || x.version || ':' || x.op || ':' || x.data, char(30))
          FROM (SELECT record_id, version, op, data FROM record_history
                 WHERE collection_id = c.id ORDER BY record_id, version) x)
           IS NOT (SELECT group_concat(h.row_id || ':' || h.revision || ':'
                                       || CASE h.operation WHEN 'insert' THEN 'create' ELSE h.operation END
                                       || ':' || h.data, char(30))
          FROM (SELECT row_id, revision, operation, data FROM app_row_history
                 WHERE app_id = c.app_id ORDER BY row_id, revision) h);

INSERT INTO apps_move_check (what, bad)
SELECT 'stored bytes', count(*)
  FROM record_collections c
 WHERE c.app_id IS NOT NULL AND c.name = 'records'
   AND c.stored_bytes <> coalesce((SELECT sum(length(CAST(data AS BLOB))) FROM app_rows WHERE app_id = c.app_id), 0)
                       + coalesce((SELECT sum(length(CAST(data AS BLOB))) FROM app_row_history WHERE app_id = c.app_id), 0);

DROP TABLE apps_move_check;

CREATE TRIGGER app_rows_moved_insert
BEFORE INSERT ON app_rows
BEGIN
    SELECT RAISE(ABORT, 'the apps'' records moved to the record store');
END;

CREATE TRIGGER app_rows_moved_update
BEFORE UPDATE OF id, app_id, data, created_at, updated_at, revision,
                 created_by_agent, created_via, created_action, created_system,
                 updated_by_agent, updated_via, updated_action, updated_system, updated_agent_effect,
                 deleted_at, deleted_by_agent, deleted_via, deleted_action
ON app_rows
BEGIN
    SELECT RAISE(ABORT, 'the apps'' records moved to the record store');
END;

CREATE TRIGGER app_rows_moved_people
BEFORE UPDATE OF created_by, updated_by, deleted_by, created_publication ON app_rows
WHEN (NEW.created_by IS NOT NULL AND NEW.created_by IS NOT OLD.created_by)
  OR (NEW.updated_by IS NOT NULL AND NEW.updated_by IS NOT OLD.updated_by)
  OR (NEW.deleted_by IS NOT NULL AND NEW.deleted_by IS NOT OLD.deleted_by)
  OR (NEW.created_publication IS NOT NULL AND NEW.created_publication IS NOT OLD.created_publication)
BEGIN
    SELECT RAISE(ABORT, 'the apps'' records moved to the record store');
END;

CREATE TRIGGER app_row_history_moved_insert
BEFORE INSERT ON app_row_history
BEGIN
    SELECT RAISE(ABORT, 'the apps'' records moved to the record store');
END;
