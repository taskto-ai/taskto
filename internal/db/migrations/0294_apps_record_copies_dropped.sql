-- The apps' records have been in the record store (internal/recordstore) since 0155, and the
-- apps read and write only there since 0156. 0157 dropped the views that kept the old names
-- (app_rows, app_row_history) and the counter app_row_ids. What was left were the copies
-- 0155 froze of the data from before the move, app_rows_moved and app_row_history_moved,
-- read by nothing and kept read-only with their triggers, which the retention sweep trimmed
-- along with the records.
--
-- They go now, with their indexes and triggers. No foreign key, view or trigger of another
-- table names them (a test checks), the store holds every record they held, and the search
-- queue, the effects, operations, attachments, receipts, payment references and message
-- tables already refer to records. The store's history keeps at most
-- its cap of revisions per record, so a history entry trimmed from the store since the move
-- is gone with the copy. The history copy is dropped first, since it refers to the rows' copy.

DROP TABLE app_row_history_moved;
DROP TABLE app_rows_moved;
