-- When a reader suggested a message and when a child conversation asked its question, in milliseconds, so
-- that the list of what waits for a person (internal/waiting) can say since when. NULL for what was already
-- there before this migration.
ALTER TABLE conversation_suggestions ADD COLUMN created_at INTEGER;
ALTER TABLE conversation_children ADD COLUMN asked_at INTEGER;

-- Since when a routine waits for its owner to accept it, in milliseconds: when it was made, when its
-- acceptance ended (also by a change of the sign-in, which touches nothing else of the routine), or when
-- another agent or account was chosen for it. NULL for a routine from before this migration.
ALTER TABLE routines ADD COLUMN unaccepted_since INTEGER;

CREATE TRIGGER routines_unaccepted_when_made AFTER INSERT ON routines
WHEN NEW.accepted_at IS NULL AND NEW.unaccepted_since IS NULL
BEGIN
    UPDATE routines SET unaccepted_since = CAST(unixepoch('subsec') * 1000 AS INTEGER) WHERE id = NEW.id;
END;

CREATE TRIGGER routines_unaccepted_again AFTER UPDATE OF accepted_at, provider, cli_account ON routines
WHEN NEW.accepted_at IS NULL
    AND (OLD.accepted_at IS NOT NULL OR NEW.provider <> OLD.provider OR NEW.cli_account <> OLD.cli_account)
BEGIN
    UPDATE routines SET unaccepted_since = CAST(unixepoch('subsec') * 1000 AS INTEGER) WHERE id = NEW.id;
END;
