-- The apps' records will move into the record store keeping their ids (app_rows.id),
-- which other tables, attachments and offline clients hold. Until then both tables give
-- ids, so the store's are started far above the apps': a record the store makes before
-- the move never takes an id an app's record has or will have. AUTOINCREMENT keeps the
-- counter in sqlite_sequence and never goes back.
--
-- Records the store made before this migration started at 1, like the apps' rows, so they
-- are renumbered above the floor, in their order: their history follows them, and so does
-- every ref to them (a ref field, a list of refs, or a removed one, in a record, in its
-- history, or as a field's default in a declaration and its history), which only ever
-- names a record of the store. A ref the store took as a whole number written 1.0 or 1e0
-- is renumbered as well.
--
-- From here until the move, each side's counter follows the other's: a record the store
-- makes raises the apps' high-water mark, and a row an app makes raises the store's
-- counter, so neither gives an id the other gave, whatever their counters were.
--
-- Ids stay at most 2^53 - 1, which JSON clients read exactly: a database whose ids would
-- go past it stops here, naming the check (record_ids_room), and changes nothing.

INSERT INTO sqlite_sequence (name, seq)
SELECT 'records', 0
 WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'records');

CREATE TEMP TABLE record_ids_base AS
SELECT max(1000000000,
           coalesce((SELECT max(id) FROM app_rows), 0),
           coalesce((SELECT high FROM app_row_ids WHERE id = 1), 0)) AS floor,
       max(1000000000,
           coalesce((SELECT max(id) FROM app_rows), 0),
           coalesce((SELECT high FROM app_row_ids WHERE id = 1), 0),
           coalesce((SELECT max(id) FROM records), 0),
           coalesce((SELECT seq FROM sqlite_sequence WHERE name = 'records'), 0)) AS base;

CREATE TEMP TABLE record_ids_room (
    fits INTEGER NOT NULL,
    CONSTRAINT record_ids_room CHECK (fits)
);

INSERT INTO record_ids_room (fits)
SELECT b.base <= 9007199254740991 - (SELECT count(*) FROM records WHERE id <= b.floor)
  FROM record_ids_base b;

CREATE TEMP TABLE record_ids_moved (old INTEGER PRIMARY KEY, new INTEGER NOT NULL UNIQUE);

INSERT INTO record_ids_moved (old, new)
SELECT r.id, b.base + row_number() OVER (ORDER BY r.id)
  FROM records r, record_ids_base b
 WHERE r.id <= b.floor;

UPDATE records SET id = (SELECT m.new FROM record_ids_moved m WHERE m.old = records.id)
 WHERE id IN (SELECT old FROM record_ids_moved);

UPDATE record_history SET record_id = (SELECT m.new FROM record_ids_moved m WHERE m.old = record_history.record_id)
 WHERE record_id IN (SELECT old FROM record_ids_moved);

CREATE TEMP TABLE record_ref_fields AS
SELECT c.id AS collection_id, f.key AS name,
       CASE WHEN f.value ->> '$.type' = 'ref' THEN 'one' ELSE 'list' END AS kind
  FROM record_collections c, json_each(c.declaration, '$.fields') f
 WHERE f.value ->> '$.type' = 'ref' OR (f.value ->> '$.type' = 'list' AND f.value ->> '$.items.type' = 'ref')
UNION
SELECT c.id, f.key, CASE WHEN f.value ->> '$.type' = 'ref' THEN 'one' ELSE 'list' END
  FROM record_collections c, json_each(c.declaration, '$.removed') f
 WHERE f.value ->> '$.type' = 'ref' OR (f.value ->> '$.type' = 'list' AND f.value ->> '$.items.type' = 'ref');

UPDATE records
   SET data = (SELECT json_group_object(j.key,
                   CASE (SELECT kind FROM record_ref_fields x WHERE x.collection_id = records.collection_id AND x.name = j.key) || j.type
                       WHEN 'oneinteger' THEN coalesce((SELECT m.new FROM record_ids_moved m WHERE m.old = j.value),
                                                json(records.data -> j.fullkey))
                       WHEN 'onereal' THEN coalesce((SELECT m.new FROM record_ids_moved m WHERE m.old = j.value),
                                             json(records.data -> j.fullkey))
                       WHEN 'listarray' THEN json((SELECT json_group_array(coalesce((SELECT m.new FROM record_ids_moved m WHERE e.type IN ('integer', 'real') AND m.old = e.value),
                                                                          json(j.value -> e.fullkey)) ORDER BY e.id)
                                           FROM json_each(j.value) e))
                       ELSE json(records.data -> j.fullkey) END)
                 FROM json_each(records.data) j)
 WHERE EXISTS (SELECT 1 FROM record_ids_moved)
   AND collection_id IN (SELECT collection_id FROM record_ref_fields);

UPDATE record_history
   SET data = (SELECT json_group_object(j.key,
                   CASE (SELECT kind FROM record_ref_fields x WHERE x.collection_id = record_history.collection_id AND x.name = j.key) || j.type
                       WHEN 'oneinteger' THEN coalesce((SELECT m.new FROM record_ids_moved m WHERE m.old = j.value),
                                                json(record_history.data -> j.fullkey))
                       WHEN 'onereal' THEN coalesce((SELECT m.new FROM record_ids_moved m WHERE m.old = j.value),
                                             json(record_history.data -> j.fullkey))
                       WHEN 'listarray' THEN json((SELECT json_group_array(coalesce((SELECT m.new FROM record_ids_moved m WHERE e.type IN ('integer', 'real') AND m.old = e.value),
                                                                          json(j.value -> e.fullkey)) ORDER BY e.id)
                                           FROM json_each(j.value) e))
                       ELSE json(record_history.data -> j.fullkey) END)
                 FROM json_each(record_history.data) j)
 WHERE EXISTS (SELECT 1 FROM record_ids_moved)
   AND collection_id IN (SELECT collection_id FROM record_ref_fields);

CREATE TEMP TABLE record_declarations (id INTEGER PRIMARY KEY, kind TEXT NOT NULL, declaration TEXT NOT NULL);

INSERT INTO record_declarations (id, kind, declaration)
SELECT id, 'collection', declaration FROM record_collections WHERE EXISTS (SELECT 1 FROM record_ids_moved)
UNION ALL
SELECT -id, 'history', declaration FROM record_collection_history WHERE EXISTS (SELECT 1 FROM record_ids_moved);

CREATE TEMP TABLE record_default_refs AS
SELECT d.id, p.part, f.key AS name,
       CASE WHEN f.value ->> '$.type' = 'ref' THEN 'one' ELSE 'list' END AS kind,
       f.value AS field
  FROM record_declarations d, (SELECT 'fields' AS part UNION ALL SELECT 'removed') p,
       json_each(d.declaration, '$.' || p.part) f
 WHERE json_type(f.value, '$.default') IS NOT NULL
   AND (f.value ->> '$.type' = 'ref' OR (f.value ->> '$.type' = 'list' AND f.value ->> '$.items.type' = 'ref'));

UPDATE record_default_refs
   SET field = json_set(field, '$.default',
                 CASE kind || json_type(field, '$.default')
                     WHEN 'oneinteger' THEN coalesce((SELECT m.new FROM record_ids_moved m WHERE m.old = field ->> '$.default'),
                                              json(field -> '$.default'))
                     WHEN 'onereal' THEN coalesce((SELECT m.new FROM record_ids_moved m WHERE m.old = field ->> '$.default'),
                                           json(field -> '$.default'))
                     WHEN 'listarray' THEN json((SELECT json_group_array(coalesce((SELECT m.new FROM record_ids_moved m WHERE e.type IN ('integer', 'real') AND m.old = e.value),
                                                                        json(field -> e.fullkey)) ORDER BY e.id)
                                         FROM json_each(field, '$.default') e))
                     ELSE json(field -> '$.default') END);

UPDATE record_declarations
   SET declaration = json_set(declaration, '$.fields',
                       json((SELECT json_group_object(f.key,
                                json(coalesce((SELECT x.field FROM record_default_refs x
                                                WHERE x.id = record_declarations.id AND x.part = 'fields' AND x.name = f.key),
                                              f.value)))
                               FROM json_each(record_declarations.declaration, '$.fields') f)))
 WHERE id IN (SELECT id FROM record_default_refs WHERE part = 'fields');

UPDATE record_declarations
   SET declaration = json_set(declaration, '$.removed',
                       json((SELECT json_group_object(f.key,
                                json(coalesce((SELECT x.field FROM record_default_refs x
                                                WHERE x.id = record_declarations.id AND x.part = 'removed' AND x.name = f.key),
                                              f.value)))
                               FROM json_each(record_declarations.declaration, '$.removed') f)))
 WHERE id IN (SELECT id FROM record_default_refs WHERE part = 'removed');

UPDATE record_collections
   SET declaration = (SELECT d.declaration FROM record_declarations d WHERE d.id = record_collections.id)
 WHERE id IN (SELECT id FROM record_default_refs);

UPDATE record_collection_history
   SET declaration = (SELECT d.declaration FROM record_declarations d WHERE d.id = -record_collection_history.id)
 WHERE -id IN (SELECT id FROM record_default_refs);

UPDATE sqlite_sequence
   SET seq = max(seq, 1000000000,
                 coalesce((SELECT max(id) FROM app_rows), 0),
                 coalesce((SELECT high FROM app_row_ids WHERE id = 1), 0),
                 coalesce((SELECT max(new) FROM record_ids_moved), 0))
 WHERE name = 'records';

UPDATE app_row_ids
   SET high = max(high, coalesce((SELECT max(id) FROM records), 0))
 WHERE id = 1;

CREATE TRIGGER records_ids_beside_apps
AFTER INSERT ON records
BEGIN
    UPDATE app_row_ids SET high = max(high, NEW.id) WHERE id = 1;
END;

CREATE TRIGGER app_rows_ids_beside_records
AFTER INSERT ON app_rows
BEGIN
    UPDATE sqlite_sequence SET seq = max(seq, NEW.id) WHERE name = 'records';
END;

DROP TABLE record_default_refs;
DROP TABLE record_declarations;
DROP TABLE record_ref_fields;
DROP TABLE record_ids_moved;
DROP TABLE record_ids_room;
DROP TABLE record_ids_base;
