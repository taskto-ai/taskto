-- Where a person's agent browser runs. No row is this server. A row names one of the person's own
-- paired computers and is never turned back into "this server" by anything but the person: nodes
-- are removed softly (removed_at) and a confirmed node is never deleted, so the cascade below only
-- follows the person's own deletion, and a removed computer is told to the person as gone.
CREATE TABLE browser_locations (
    user_id INTEGER PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    node_id INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    set_at  INTEGER NOT NULL
) STRICT;

-- The computer chosen is the person's own, confirmed and not removed at the moment of the write.
-- Removing it later does not touch the row.
CREATE TRIGGER browser_locations_node_insert BEFORE INSERT ON browser_locations
WHEN NOT EXISTS (SELECT 1 FROM nodes WHERE id = NEW.node_id AND user_id = NEW.user_id AND confirmed_at IS NOT NULL AND removed_at IS NULL)
BEGIN
    SELECT RAISE(ABORT, 'the browser can only run on the owner''s own paired computer');
END;
CREATE TRIGGER browser_locations_node_update BEFORE UPDATE OF user_id, node_id ON browser_locations
WHEN NOT EXISTS (SELECT 1 FROM nodes WHERE id = NEW.node_id AND user_id = NEW.user_id AND confirmed_at IS NOT NULL AND removed_at IS NULL)
BEGIN
    SELECT RAISE(ABORT, 'the browser can only run on the owner''s own paired computer');
END;
