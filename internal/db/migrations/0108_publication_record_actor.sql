-- A form submission has no user actor. Keep the publication separately from
-- integration actors, and allow its removal to clear the foreign key.
ALTER TABLE app_rows ADD COLUMN created_publication INTEGER REFERENCES publications (id) ON DELETE SET NULL;
ALTER TABLE app_row_history ADD COLUMN actor_publication INTEGER REFERENCES publications (id) ON DELETE SET NULL
    CHECK (actor_publication IS NULL OR (actor IS NULL AND actor_system IS NULL AND actor_agent_effect IS NULL));

CREATE TRIGGER app_row_history_publication_immutable
BEFORE UPDATE OF actor_publication ON app_row_history
WHEN NEW.actor_publication IS NOT NULL OR OLD.actor_publication IS NULL
    OR EXISTS (SELECT 1 FROM publications WHERE id = OLD.actor_publication)
BEGIN
    SELECT RAISE(ABORT, 'a row''s history is never rewritten');
END;
