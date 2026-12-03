-- A workspace grant of a node always belongs to the node's own owner: the foreign key to
-- memberships alone would accept another member's membership for someone else's node.
CREATE TRIGGER node_workspaces_owner_insert BEFORE INSERT ON node_workspaces
WHEN NEW.user_id IS NOT (SELECT user_id FROM nodes WHERE id = NEW.node_id)
BEGIN
    SELECT RAISE(ABORT, 'node workspace grant must belong to the node owner');
END;
CREATE TRIGGER node_workspaces_owner_update BEFORE UPDATE OF node_id, user_id ON node_workspaces
WHEN NEW.user_id IS NOT (SELECT user_id FROM nodes WHERE id = NEW.node_id)
BEGIN
    SELECT RAISE(ABORT, 'node workspace grant must belong to the node owner');
END;
