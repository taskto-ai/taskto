-- The computers on which their owner turned the terminal on in Settings, with their password. It is
-- one of the switches a terminal on a computer needs: the server's operator and the computer itself
-- have theirs, and this row stands for neither. A computer without a row has it off. The id is never
-- given twice, so a terminal that began before the switch was turned off and on again can tell the
-- two apart. The row ends when the person turns it off, when the computer is removed or when its
-- last workspace grant is taken away, so access that comes back brings no terminal with it. Nothing
-- typed or shown in a terminal is ever stored.
CREATE TABLE node_terminals (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    node_id      INTEGER NOT NULL UNIQUE REFERENCES nodes (id) ON DELETE CASCADE,
    user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    turned_on_at INTEGER NOT NULL
) STRICT;

CREATE INDEX node_terminals_user ON node_terminals (user_id, node_id);

CREATE TRIGGER node_terminals_node_removed AFTER UPDATE OF removed_at ON nodes
WHEN NEW.removed_at IS NOT NULL AND OLD.removed_at IS NULL
BEGIN
    DELETE FROM node_terminals WHERE node_id = NEW.id;
END;

CREATE TRIGGER node_terminals_last_grant_removed AFTER DELETE ON node_workspaces
WHEN NOT EXISTS (SELECT 1 FROM node_workspaces WHERE node_id = OLD.node_id)
BEGIN
    DELETE FROM node_terminals WHERE node_id = OLD.node_id;
END;
