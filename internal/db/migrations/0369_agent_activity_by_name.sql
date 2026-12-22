-- The admins' by-name agent activity view is off until an admin turns it on, for the
-- workspaces that exist now and for new ones.
ALTER TABLE workspaces ADD COLUMN agent_activity_by_name INTEGER NOT NULL DEFAULT 0 CHECK (agent_activity_by_name IN (0, 1));
