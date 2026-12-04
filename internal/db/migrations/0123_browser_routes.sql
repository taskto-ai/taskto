-- Through whom a person's server-side agent browser reaches the internet. No row is this server's
-- own address. A row names one of the person's own paired computers, and the browser refuses to
-- start while the row cannot be used (the computer was removed, lost its workspaces, or the
-- database could not be read): the only way back to the server's address is the person deleting the
-- row. Computers are removed softly and a confirmed one is never deleted, so the cascade below only
-- follows the person's own deletion.
CREATE TABLE browser_routes (
    user_id INTEGER PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    node_id INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    set_at  INTEGER NOT NULL
) STRICT;

CREATE TRIGGER browser_routes_node_insert BEFORE INSERT ON browser_routes
WHEN NOT EXISTS (SELECT 1 FROM nodes WHERE id = NEW.node_id AND user_id = NEW.user_id AND confirmed_at IS NOT NULL AND removed_at IS NULL)
BEGIN
    SELECT RAISE(ABORT, 'the browser can only route through the owner''s own paired computer');
END;
CREATE TRIGGER browser_routes_node_update BEFORE UPDATE OF user_id, node_id ON browser_routes
WHEN NOT EXISTS (SELECT 1 FROM nodes WHERE id = NEW.node_id AND user_id = NEW.user_id AND confirmed_at IS NOT NULL AND removed_at IS NULL)
BEGIN
    SELECT RAISE(ABORT, 'the browser can only route through the owner''s own paired computer');
END;
