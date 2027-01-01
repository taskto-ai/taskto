-- What the coding agent had asked and nobody had answered when the run was last looked at: a JSON list of
-- the tool, the kind of action and its input. It is kept only while the run waits for its owner, and after
-- a run that ended with the question open, so that the owner can see what was asked.
ALTER TABLE routine_runs ADD COLUMN asked TEXT NOT NULL DEFAULT '' CHECK (asked = '' OR json_valid(asked));

-- Each time the owner continued the run after it had ended: a JSON list of when, and of the code the run
-- had ended with. One that the agent turned out not to have taken, after its owner was told it goes on, stays
-- with "refused" set, so that the owner sees it.
ALTER TABLE routine_runs ADD COLUMN continued TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(continued));

-- How many times a new attempt of the run was sent, taken or not. It only grows: it numbers the audit log's events.
ALTER TABLE routine_runs ADD COLUMN sendings INTEGER NOT NULL DEFAULT 0;

-- What was asked goes with the conversation it was asked in, whoever deletes that: its owner, the trash, or the
-- purge of an account or of a workspace.
CREATE TRIGGER routine_asked_with_conversation BEFORE DELETE ON conversations
WHEN OLD.origin_kind = 'routine'
BEGIN
    UPDATE routine_runs SET asked = '' WHERE asked <> '' AND id = CAST(substr(OLD.origin, length('routine-run:') + 1) AS INTEGER);
END;
