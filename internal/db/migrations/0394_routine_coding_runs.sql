-- A run on a coding agent keeps a fingerprint of what its owner had accepted when the run began, and
-- whether its turn may have run. The turn itself, and the stop it may be owed, is a row of
-- unattended_turns.
ALTER TABLE routine_runs ADD COLUMN acceptance TEXT NOT NULL DEFAULT '' CHECK (length(acceptance) <= 64);
ALTER TABLE routine_runs ADD COLUMN cli_ran INTEGER NOT NULL DEFAULT 0 CHECK (cli_ran IN (0, 1));
-- Why a policy refused the run's model, shown with its error code.
ALTER TABLE routine_runs ADD COLUMN error_reason TEXT NOT NULL DEFAULT '' CHECK (length(error_reason) <= 64);
