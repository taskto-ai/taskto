-- A run on a coding agent that waits for its owner's answer stays running. It
-- keeps why it waits, until when, and the working time it had used when the
-- wait began. Waiting moves resumed_at on, so that it uses none of the run's
-- time to work.
ALTER TABLE routine_runs ADD COLUMN wait_reason TEXT NOT NULL DEFAULT '' CHECK (wait_reason IN ('', 'approval'));
ALTER TABLE routine_runs ADD COLUMN wait_until TEXT;
ALTER TABLE routine_runs ADD COLUMN worked_ms INTEGER NOT NULL DEFAULT 0 CHECK (worked_ms >= 0);
