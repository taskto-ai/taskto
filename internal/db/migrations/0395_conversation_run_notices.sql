-- What the server knows of a chat for its owner's notices (internal/conversations/turn_notices.go).
-- watched says that the agent runtime may have a run whose end isn't handled yet: it is set before an
-- owner's message or continue is sent (marked_at, and since for the first time) and cleared once the
-- runtime has nothing left. handled_run is the runtime's id of the last run that was handled; it only
-- goes up, so no run is handled twice. in_front and front_until (internal/notifications/presence.go)
-- say when the owner last had the chat in front. closed_until is when the chat was last put away or taken
-- back: a run that ended by then has nothing to tell, also when it wasn't handled yet, and a hand-over in a
-- run that began by then doesn't wait. Times are milliseconds. No text is kept.
CREATE TABLE conversation_run_state (
    conversation_id INTEGER PRIMARY KEY REFERENCES conversations (id) ON DELETE CASCADE,
    watched         INTEGER NOT NULL DEFAULT 0 CHECK (watched IN (0, 1)),
    since           INTEGER,
    marked_at       INTEGER,
    handled_run     INTEGER NOT NULL DEFAULT 0,
    closed_until    INTEGER NOT NULL DEFAULT 0,
    in_front        INTEGER NOT NULL DEFAULT 0 CHECK (in_front IN (0, 1)),
    front_until     INTEGER NOT NULL DEFAULT 0,
    CHECK (watched = 0 OR (since IS NOT NULL AND marked_at IS NOT NULL))
) STRICT;
CREATE INDEX conversation_run_state_watched ON conversation_run_state (conversation_id) WHERE watched = 1;
CREATE INDEX conversation_run_state_in_front ON conversation_run_state (conversation_id) WHERE in_front = 1;

-- One row per run that was handled, told or not, written with its notice. goes_on says that a usage limit
-- ended it and the server continues it by itself; the run that does takes over own, handed_over and ran_ms.
-- handed_over is where the run handed the browser over, as the runtime's id of the last message or entry
-- before it: a message with a higher id is an answer.
-- waiting_since is set when the run handed the browser over to its owner. A row is closed when there is
-- nothing (more) to tell or wait for, and is never opened again.
CREATE TABLE conversation_run_notices (
    conversation_id INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    run_id          INTEGER NOT NULL,
    handled_at      INTEGER NOT NULL,
    ended_at        INTEGER NOT NULL,
    ran_ms          INTEGER NOT NULL,
    own             INTEGER NOT NULL CHECK (own IN (0, 1)),
    handed_over     INTEGER,
    goes_on         INTEGER NOT NULL CHECK (goes_on IN (0, 1)),
    waiting_since   INTEGER,
    closed_at       INTEGER,
    PRIMARY KEY (conversation_id, run_id),
    CHECK (waiting_since IS NULL OR handed_over IS NOT NULL)
) STRICT, WITHOUT ROWID;
CREATE INDEX conversation_run_notices_open ON conversation_run_notices (conversation_id, run_id) WHERE closed_at IS NULL;
CREATE INDEX conversation_run_notices_handled ON conversation_run_notices (handled_at);
CREATE TRIGGER conversation_run_notices_stay_closed BEFORE UPDATE OF closed_at ON conversation_run_notices
WHEN OLD.closed_at IS NOT NULL AND NEW.closed_at IS NOT OLD.closed_at
BEGIN
    SELECT RAISE(ABORT, 'a closed run stays closed');
END;

-- A chat that is put away has nothing left to tell, also after it comes back.
CREATE TRIGGER conversation_put_away_closes_runs AFTER UPDATE OF archived_at, trashed_at ON conversations
WHEN NEW.archived_at IS NOT OLD.archived_at OR NEW.trashed_at IS NOT OLD.trashed_at
BEGIN
    UPDATE conversation_run_state SET closed_until = CAST(unixepoch('subsec') * 1000 AS INTEGER) WHERE conversation_id = NEW.id;
    UPDATE conversation_run_notices SET closed_at = CAST(unixepoch('subsec') * 1000 AS INTEGER)
    WHERE conversation_id = NEW.id AND closed_at IS NULL;
END;

-- The hand-overs in which the agent still waits for the owner in the browser.
CREATE VIEW conversation_browser_waits AS
SELECT conversation_id, run_id, waiting_since FROM conversation_run_notices
WHERE waiting_since IS NOT NULL AND closed_at IS NULL;
