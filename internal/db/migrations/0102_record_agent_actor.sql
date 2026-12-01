-- An agent reply is attributed to the effect that caused it. Separate columns preserve the
-- integration actor checks without rebuilding app_rows, which other tables reference.
ALTER TABLE app_rows ADD COLUMN updated_agent_effect INTEGER
    CHECK (updated_agent_effect IS NULL OR (updated_agent_effect > 0 AND updated_system IS NULL));
ALTER TABLE app_row_history ADD COLUMN actor_agent_effect INTEGER
    CHECK (actor_agent_effect IS NULL OR (actor_agent_effect > 0 AND actor IS NULL AND actor_system IS NULL));

DROP TRIGGER app_row_history_immutable;
CREATE TRIGGER app_row_history_immutable
BEFORE UPDATE OF id, app_id, row_id, revision, operation, data, at, actor_agent, actor_via, actor_system, actor_agent_effect, action, synthetic
ON app_row_history
BEGIN
    SELECT RAISE(ABORT, 'a row''s history is never rewritten');
END;
