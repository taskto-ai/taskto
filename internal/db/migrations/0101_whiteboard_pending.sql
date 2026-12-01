-- A snapshot commit in flight (docs/whiteboard.md): the save notes the version and seq it is
-- about to commit before it commits, so a crash between the commit and the row is finished at the
-- next load, from the document's version, instead of dropping the log of later batches.

ALTER TABLE whiteboards ADD COLUMN pending_version TEXT NOT NULL DEFAULT '';
ALTER TABLE whiteboards ADD COLUMN pending_seq INTEGER NOT NULL DEFAULT 0 CHECK (pending_seq >= 0);
