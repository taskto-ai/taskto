-- Routine guardrails: a pre-check command that runs before the agent is woken, the breaker's
-- bookkeeping (why a routine was paused, how many runs failed in a row, the agent calls of the
-- last 24 hours, one per run, so reserving a call twice for a run counts it once) and the last
-- result of the check.

ALTER TABLE routines ADD COLUMN precheck TEXT NOT NULL DEFAULT '' CHECK (length(precheck) <= 1000);
ALTER TABLE routines ADD COLUMN paused_reason TEXT NOT NULL DEFAULT '' CHECK (paused_reason IN ('', 'calls', 'failures', 'admin'));
ALTER TABLE routines ADD COLUMN failures_in_row INTEGER NOT NULL DEFAULT 0 CHECK (failures_in_row >= 0);
ALTER TABLE routines ADD COLUMN check_state TEXT NOT NULL DEFAULT '' CHECK (check_state IN ('', 'news', 'nothing_new', 'failed', 'timed_out', 'unavailable'));
ALTER TABLE routines ADD COLUMN check_exit INTEGER;
ALTER TABLE routines ADD COLUMN check_log TEXT NOT NULL DEFAULT '' CHECK (length(check_log) <= 4000);
ALTER TABLE routines ADD COLUMN check_at TEXT;
ALTER TABLE routines ADD COLUMN check_reserved_at TEXT;

ALTER TABLE routine_runs ADD COLUMN context TEXT NOT NULL DEFAULT '' CHECK (length(context) <= 16384);

CREATE TABLE routine_agent_calls (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    routine_id INTEGER NOT NULL REFERENCES routines (id) ON DELETE CASCADE,
    run_id     INTEGER NOT NULL UNIQUE,
    at         TEXT NOT NULL
) STRICT;

CREATE INDEX routine_agent_calls_by_routine ON routine_agent_calls (routine_id, at);
