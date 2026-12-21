-- How many rows the batches of a workspace's purge have removed so far, by table name, so that the audit
-- event written when the purge finishes counts what went in every pass and not only the last one. Counts
-- only (a JSON object of numbers), never a value; the purge adds to it in the transaction of each batch.
ALTER TABLE workspace_deletions ADD COLUMN purge_removed TEXT NOT NULL DEFAULT '{}'
    CHECK (json_valid(purge_removed) AND json_type(purge_removed) = 'object');
