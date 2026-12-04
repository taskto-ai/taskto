-- An admin's switch for paired computers, per workspace (docs/paired-computers.md, Admin control).
-- Turning it off drops the workspace from every computer in the statement that turns it off, from any
-- writer, and the schema refuses a grant in a workspace where it is off, by insert and by move.
ALTER TABLE workspaces ADD COLUMN nodes TEXT NOT NULL DEFAULT 'allowed' CHECK (nodes IN ('allowed', 'off'));

CREATE TRIGGER workspaces_nodes_off AFTER UPDATE OF nodes ON workspaces
WHEN NEW.nodes = 'off'
BEGIN
    DELETE FROM node_workspaces WHERE workspace_id = NEW.id;
END;

CREATE TRIGGER node_workspaces_allowed_insert BEFORE INSERT ON node_workspaces
WHEN (SELECT nodes FROM workspaces WHERE id = NEW.workspace_id) = 'off'
BEGIN
    SELECT RAISE(ABORT, 'computers are turned off in this workspace');
END;

CREATE TRIGGER node_workspaces_allowed_update BEFORE UPDATE OF workspace_id ON node_workspaces
WHEN (SELECT nodes FROM workspaces WHERE id = NEW.workspace_id) = 'off'
BEGIN
    SELECT RAISE(ABORT, 'computers are turned off in this workspace');
END;
