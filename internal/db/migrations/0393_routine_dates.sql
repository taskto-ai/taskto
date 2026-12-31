ALTER TABLE routines ADD COLUMN once_on TEXT NOT NULL DEFAULT ''
    CHECK (once_on = '' OR length(once_on) = 10);
ALTER TABLE routines ADD COLUMN end_date TEXT NOT NULL DEFAULT ''
    CHECK (end_date = '' OR (once_on = '' AND length(end_date) = 10));

-- Keep a final turn eligible for its normal retries until it settles.
ALTER TABLE routines ADD COLUMN final_run_id INTEGER REFERENCES routine_runs(id) ON DELETE SET NULL;
CREATE INDEX routines_final_run ON routines(final_run_id) WHERE final_run_id IS NOT NULL;

-- The owner reviewed the dates along with the calendar. Saving the same dates
-- (for example, when changing notifications) keeps that review valid.
CREATE TRIGGER routines_end_acceptance_on_date_edit
AFTER UPDATE OF once_on, end_date ON routines
WHEN OLD.accepted_at IS NOT NULL AND (NEW.once_on <> OLD.once_on OR NEW.end_date <> OLD.end_date)
BEGIN
    UPDATE routines SET accepted_at=NULL, accepted_login=NULL, accepted_by=NULL WHERE id=NEW.id;
END;
