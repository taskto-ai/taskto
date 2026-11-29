-- A member who leaves a workspace takes their scheduled jobs with them (0038), the job that was to
-- remove their ended continue attempts included. The attempts that already ended have nothing
-- left to wait for, so they go in the same transaction. Live attempts are left to the sweep of
-- the next continue.
CREATE TRIGGER memberships_drop_ended_attempts
AFTER DELETE ON memberships
BEGIN
    DELETE FROM continue_attempts
    WHERE ended_at IS NOT NULL
      AND conversation_id IN (
          SELECT id FROM conversations WHERE owner_id = OLD.user_id AND workspace_id = OLD.workspace_id);
END;
