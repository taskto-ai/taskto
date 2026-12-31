-- The chat a "conversation_permissions_changed" event is about, for the person's own report of what a
-- sign-in found in the agent's browser did (docs/agent-browser.md). Like audit_events.session, no
-- route, export or log line returns it: the admins' log says who changed the permission, not in
-- which chat. NULL for every event from before this migration. It is no foreign key, since a
-- chat's id is never given twice, so one that is gone leads nowhere.
ALTER TABLE audit_events ADD COLUMN conversation_id INTEGER;
