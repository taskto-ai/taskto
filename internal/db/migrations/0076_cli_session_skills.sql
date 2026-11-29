-- A hash of the skills index a CLI session has been told, so a resumed session is told again only
-- when the index changed. Empty: it has not been told one.
ALTER TABLE cli_sessions ADD COLUMN skills_hash TEXT NOT NULL DEFAULT '';
