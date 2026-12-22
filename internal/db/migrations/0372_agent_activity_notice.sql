-- The members' notice about the admins' agent activity view. A workspace's number goes up by one each
-- time its view by name is turned on or off; a membership keeps the number its person last confirmed,
-- 0 for none, so the notice is due while the two differ. Everyone is due once after this migration.
-- The confirmed number goes with the membership, so a person who comes back is told again.
ALTER TABLE workspaces ADD COLUMN agent_activity_notice INTEGER NOT NULL DEFAULT 1 CHECK (agent_activity_notice >= 1);
ALTER TABLE memberships ADD COLUMN agent_activity_notice_seen INTEGER NOT NULL DEFAULT 0 CHECK (agent_activity_notice_seen >= 0);
