-- The computers whose own models their owner lets the agent use, turned on in Settings with their
-- password. It is one of the two switches such a model needs: the computer itself has the other, and
-- this row doesn't stand for it. A computer without a row has it off. The id is never given twice,
-- so a call that began before the switch was turned off and on again can tell the two apart. The row
-- ends when the person turns it off, when the computer is removed or when its last workspace grant is
-- taken away. models is the last list the computer gave, a JSON list of names and sizes: no address,
-- no key and nothing of a conversation is ever stored.
CREATE TABLE node_models (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    node_id      INTEGER NOT NULL UNIQUE REFERENCES nodes (id) ON DELETE CASCADE,
    user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    turned_on_at INTEGER NOT NULL,
    program      TEXT NOT NULL,
    models       TEXT NOT NULL CHECK (json_valid(models) AND json_type(models) = 'array'),
    listed_at    INTEGER NOT NULL
) STRICT;

CREATE INDEX node_models_user ON node_models (user_id, node_id);

CREATE TRIGGER node_models_node_removed AFTER UPDATE OF removed_at ON nodes
WHEN NEW.removed_at IS NOT NULL AND OLD.removed_at IS NULL
BEGIN
    DELETE FROM node_models WHERE node_id = NEW.id;
END;

CREATE TRIGGER node_models_last_grant_removed AFTER DELETE ON node_workspaces
WHEN NOT EXISTS (SELECT 1 FROM node_workspaces WHERE node_id = OLD.node_id)
BEGIN
    DELETE FROM node_models WHERE node_id = OLD.node_id;
END;
