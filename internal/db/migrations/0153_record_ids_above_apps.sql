-- The apps' records will move into the record store keeping their ids (app_rows.id),
-- which other tables, attachments and offline clients hold. Until then both tables give
-- ids, so the store's are started far above the apps': a record the store makes before
-- the move never takes an id an app's record has or will have. AUTOINCREMENT keeps the
-- counter in sqlite_sequence and never goes back.
--
-- Records the store made before this migration started at 1, like the apps' rows, so they
-- are renumbered above the floor, in their order: their history follows them, and so does
-- every ref to them (a ref field, a list of refs, or a removed one, in a record or in its
-- history), which only ever names a record of the store.

INSERT INTO sqlite_sequence (name, seq)
SELECT 'records', 0
 WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'records');

CREATE TEMP TABLE record_ids_moved (old INTEGER PRIMARY KEY, new INTEGER NOT NULL UNIQUE);

INSERT INTO record_ids_moved (old, new)
SELECT r.id, b.base + row_number() OVER (ORDER BY r.id)
  FROM records r,
       (SELECT max(1000000000,
                   coalesce((SELECT max(id) FROM app_rows), 0),
                   coalesce((SELECT high FROM app_row_ids WHERE id = 1), 0),
                   coalesce((SELECT max(id) FROM records), 0),
                   coalesce((SELECT seq FROM sqlite_sequence WHERE name = 'records'), 0)) AS base) b
 WHERE r.id <= max(1000000000,
                   coalesce((SELECT max(id) FROM app_rows), 0),
                   coalesce((SELECT high FROM app_row_ids WHERE id = 1), 0));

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
                       WHEN 'listarray' THEN json((SELECT json_group_array(coalesce((SELECT m.new FROM record_ids_moved m WHERE e.type IN ('integer', 'real') AND m.old = e.value),
                                                                          json(j.value -> e.fullkey)) ORDER BY e.id)
                                           FROM json_each(j.value) e))
                       ELSE json(record_history.data -> j.fullkey) END)
                 FROM json_each(record_history.data) j)
 WHERE EXISTS (SELECT 1 FROM record_ids_moved)
   AND collection_id IN (SELECT collection_id FROM record_ref_fields);

UPDATE sqlite_sequence
   SET seq = max(seq, 1000000000,
                 coalesce((SELECT max(id) FROM app_rows), 0),
                 coalesce((SELECT high FROM app_row_ids WHERE id = 1), 0),
                 coalesce((SELECT max(new) FROM record_ids_moved), 0))
 WHERE name = 'records';

DROP TABLE record_ref_fields;
DROP TABLE record_ids_moved;
