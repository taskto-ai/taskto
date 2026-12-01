-- A form submission has no user actor. Keep the publication separately from
-- integration actors, and allow its removal to clear the foreign key.
ALTER TABLE app_rows ADD COLUMN created_publication INTEGER REFERENCES publications (id) ON DELETE SET NULL;
ALTER TABLE app_row_history ADD COLUMN actor_publication INTEGER REFERENCES publications (id) ON DELETE SET NULL
    CHECK (actor_publication IS NULL OR (actor IS NULL AND actor_system IS NULL AND actor_agent_effect IS NULL));

DROP TRIGGER app_row_history_immutable;
CREATE TRIGGER app_row_history_immutable
BEFORE UPDATE OF id, app_id, row_id, revision, operation, data, at, actor_agent, actor_via, actor_system, actor_agent_effect, action, synthetic
ON app_row_history
BEGIN
    SELECT RAISE(ABORT, 'a row''s history is never rewritten');
END;
CREATE TRIGGER app_row_history_publication_immutable
BEFORE UPDATE OF actor_publication ON app_row_history
WHEN NEW.actor_publication IS NOT NULL OR OLD.actor_publication IS NULL
BEGIN
    SELECT RAISE(ABORT, 'a row''s history is never rewritten');
END;
