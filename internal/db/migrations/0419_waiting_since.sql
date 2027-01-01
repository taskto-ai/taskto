-- When a reader suggested a message and when a child conversation asked its question, in milliseconds, so
-- that the list of what waits for a person (internal/waiting) can say since when. NULL for what was already
-- there before this migration.
ALTER TABLE conversation_suggestions ADD COLUMN created_at INTEGER;
ALTER TABLE conversation_children ADD COLUMN asked_at INTEGER;
