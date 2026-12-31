-- A restore pauses every active routine, so a routine says so in its reason. SQLite can't widen a
-- column's check, so the column is made again with its values.
ALTER TABLE routines ADD COLUMN paused_reason_next TEXT NOT NULL DEFAULT ''
    CHECK (paused_reason_next IN ('', 'calls', 'failures', 'admin', 'restore'));
UPDATE routines SET paused_reason_next = paused_reason;
ALTER TABLE routines DROP COLUMN paused_reason;
ALTER TABLE routines RENAME COLUMN paused_reason_next TO paused_reason;
