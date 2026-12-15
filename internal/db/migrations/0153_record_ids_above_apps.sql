-- The apps' records will move into the record store keeping their ids (app_rows.id),
-- which other tables, attachments and offline clients hold. Until then both tables give
-- ids, so the store's are started far above the apps': a record the store makes before
-- the move never takes an id an app's record has or will have, and the move doesn't have
-- to renumber anything. AUTOINCREMENT keeps the counter in sqlite_sequence and never
-- goes back.
INSERT INTO sqlite_sequence (name, seq)
SELECT 'records', 0
 WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'records');

UPDATE sqlite_sequence
   SET seq = max(seq, 1000000000,
                 coalesce((SELECT max(id) FROM app_rows), 0),
                 coalesce((SELECT high FROM app_row_ids WHERE id = 1), 0))
 WHERE name = 'records';
