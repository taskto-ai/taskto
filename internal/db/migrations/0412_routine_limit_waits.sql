-- A run on a coding agent that met its account's usage limit waits for the reset like a run that waits for
-- its owner (0402): it stays running, with a reason and a moment. The list of reasons is a CHECK of the
-- column, so the column is made again with the values it had.
ALTER TABLE routine_runs ADD COLUMN wait_reason_now TEXT NOT NULL DEFAULT '' CHECK (wait_reason_now IN ('', 'approval', 'limit'));
UPDATE routine_runs SET wait_reason_now = wait_reason WHERE wait_reason <> '';
ALTER TABLE routine_runs DROP COLUMN wait_reason;
ALTER TABLE routine_runs RENAME COLUMN wait_reason_now TO wait_reason;

-- Which attempt of the run is the current one, and the moment its working time is counted from: when it
-- was sent, less the time the earlier attempts had worked.
ALTER TABLE routine_runs ADD COLUMN attempt INTEGER NOT NULL DEFAULT 1 CHECK (attempt BETWEEN 1 AND 6);
ALTER TABLE routine_runs ADD COLUMN attempt_from TEXT;

-- waits marks a row that stands for a wait between two attempts. It never launches anything. It is here
-- so that whatever owes a running turn a stop ends the wait for good as well. after_wait is the wait an
-- attempt follows: its claim ends that row in the same transaction. continues says that the work had
-- already begun, so the turn has one launch, in the session it had.
ALTER TABLE unattended_turns ADD COLUMN waits INTEGER NOT NULL DEFAULT 0 CHECK (waits = 0 OR (waits = 1 AND launches = 0));
ALTER TABLE unattended_turns ADD COLUMN after_wait TEXT NOT NULL DEFAULT '';
ALTER TABLE unattended_turns ADD COLUMN continues INTEGER NOT NULL DEFAULT 0 CHECK (continues = 0 OR (continues = 1 AND launches <= 1));

-- A run has its own conversation, so this is one open turn or wait per run.
CREATE UNIQUE INDEX unattended_turns_one_per_run ON unattended_turns(conversation_id) WHERE kind = 'routine' AND state <> 'ended';

-- INSERT OR REPLACE and UPDATE OR REPLACE would delete the row that index protects, without the triggers
-- of a deletion, and what a row stands for never changes.
CREATE TRIGGER unattended_turns_one_open BEFORE INSERT ON unattended_turns
WHEN NEW.kind = 'routine' AND NEW.state <> 'ended'
    AND EXISTS (SELECT 1 FROM unattended_turns WHERE conversation_id = NEW.conversation_id AND kind = 'routine' AND state <> 'ended')
BEGIN
    SELECT RAISE(ABORT, 'a run has one open turn or wait');
END;

CREATE TRIGGER unattended_turns_wait_kept BEFORE UPDATE ON unattended_turns
WHEN NEW.waits <> OLD.waits OR NEW.continues <> OLD.continues OR NEW.after_wait <> OLD.after_wait OR NEW.conversation_id <> OLD.conversation_id
BEGIN
    SELECT RAISE(ABORT, 'what an unattended turn stands for never changes');
END;

-- Nothing runs during a wait, so one that is owed a stop is over at once, with no worker to ask.
CREATE TRIGGER unattended_turns_wait_stopped AFTER UPDATE OF stop_reason ON unattended_turns
WHEN NEW.waits = 1 AND NEW.stop_reason <> '' AND NEW.state <> 'ended'
BEGIN
    UPDATE unattended_turns SET state = 'ended', ended_at = CAST(unixepoch('subsec') * 1000 AS INTEGER) WHERE id = NEW.id;
END;

-- What ends a wait but not a running turn: the owner pauses the routine, acts in the run's conversation,
-- lets anyone else read it or turns waiting for limits off. Undoing it later doesn't bring the wait back.
CREATE TRIGGER unattended_waits_routine_paused AFTER UPDATE OF paused_at ON routines
WHEN NEW.paused_at IS NOT NULL
BEGIN
    UPDATE unattended_turns SET stop_reason = 'stopped' WHERE waits = 1 AND state <> 'ended' AND stop_reason = '' AND kind = 'routine'
        AND conversation_id IN (SELECT conversation_id FROM routine_runs WHERE routine_id = NEW.id AND state = 'running');
END;

CREATE TRIGGER unattended_waits_conversation_used AFTER UPDATE OF routine_interrupted ON conversations
WHEN NEW.routine_interrupted = 1
BEGIN
    UPDATE unattended_turns SET stop_reason = 'stopped' WHERE waits = 1 AND state <> 'ended' AND stop_reason = '' AND conversation_id = NEW.id;
END;

CREATE TRIGGER unattended_waits_shared AFTER INSERT ON conversation_members
BEGIN
    UPDATE unattended_turns SET stop_reason = 'not_allowed' WHERE waits = 1 AND state <> 'ended' AND stop_reason = '' AND conversation_id = NEW.conversation_id;
END;

CREATE TRIGGER unattended_waits_turned_off AFTER UPDATE OF wait_for_limit ON cli_switching
WHEN NEW.wait_for_limit = 0
BEGIN
    UPDATE unattended_turns SET stop_reason = 'wait_off' WHERE waits = 1 AND state <> 'ended' AND stop_reason = '' AND user_id = NEW.user_id;
END;

-- The reply that goes on after a limit was accepted by the agent runtime. A coding agent's run also moves
-- to its next attempt and keeps the working time it had used.
DROP TRIGGER routine_resume_admitted;
CREATE TRIGGER routine_resume_admitted AFTER UPDATE OF state ON continue_attempts
WHEN NEW.state = 'admitted' AND OLD.state = 'pending' AND NEW.wait_count > 0 AND NEW.wait_account = ''
BEGIN
    UPDATE routine_runs SET submission_id = NEW.submission_id, waiting = '', wait_reason = '', wait_until = NULL, worked_ms = 0,
        attempt = attempt + (acceptance <> ''),
        attempt_from = CASE WHEN acceptance = '' THEN NULL
            ELSE strftime('%Y-%m-%dT%H:%M:%fZ', (NEW.created_at - worked_ms) / 1000.0, 'unixepoch') END,
        resumed_at = strftime('%Y-%m-%dT%H:%M:%fZ', (NEW.created_at - CASE WHEN acceptance = '' THEN 0 ELSE worked_ms END) / 1000.0, 'unixepoch')
    WHERE waiting = NEW.id AND length(waiting) = 32 AND state = 'running' AND conversation_id = NEW.conversation_id;
END;
