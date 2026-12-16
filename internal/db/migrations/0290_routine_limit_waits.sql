ALTER TABLE conversations ADD COLUMN routine_interrupted INTEGER NOT NULL DEFAULT 0 CHECK (routine_interrupted IN (0,1));
ALTER TABLE routine_runs ADD COLUMN wait_count INTEGER NOT NULL DEFAULT 0 CHECK (wait_count BETWEEN 0 AND 5);
ALTER TABLE routine_runs ADD COLUMN waiting TEXT NOT NULL DEFAULT '';
ALTER TABLE routine_runs ADD COLUMN resumed_at TEXT;

CREATE UNIQUE INDEX routine_wait_attempt ON routine_runs(waiting) WHERE length(waiting) = 32;

CREATE TRIGGER routine_resume_admitted AFTER UPDATE OF state ON continue_attempts
WHEN NEW.state = 'admitted' AND OLD.state = 'pending' AND NEW.wait_count > 0 AND NEW.wait_account = ''
BEGIN
    UPDATE routine_runs SET submission_id = NEW.submission_id, waiting = '',
        resumed_at = strftime('%Y-%m-%dT%H:%M:%fZ', NEW.created_at / 1000.0, 'unixepoch')
    WHERE waiting = NEW.id AND length(waiting) = 32 AND state = 'running' AND conversation_id = NEW.conversation_id;
END;

CREATE TRIGGER routine_wait_deleted AFTER DELETE ON routine_runs
WHEN OLD.waiting = 'scheduled'
BEGIN
    DELETE FROM scheduled_jobs WHERE kind = 'conversation.limit' AND dedupe_key = CAST(OLD.conversation_id AS TEXT)
      AND json_extract(payload, '$.Run') = OLD.id;
END;

CREATE TRIGGER routine_wait_paused AFTER UPDATE OF paused_at ON routines
WHEN NEW.paused_at IS NOT NULL
BEGIN
    DELETE FROM scheduled_jobs WHERE kind = 'conversation.limit' AND user_id = NEW.owner_id
      AND json_extract(payload, '$.Run') IN (SELECT id FROM routine_runs WHERE routine_id = NEW.id AND waiting = 'scheduled');
END;
