-- A folder of a person's own computer that the person shared with their agent. The folder's list
-- and its paths live on the computer, in node.json; the server keeps only the id the computer made
-- for it (16 hexadecimal digits), the label the person saw when they shared it, and whether they
-- allowed writing. The server never has a path and names a folder only by this id. The row is the
-- person's consent, made with their password again; it ends when they remove it, when the computer
-- is removed or when its last workspace grant is taken away. A share's id is never given twice, so
-- a transfer that began under a share that was removed and made again can tell the two apart.
CREATE TABLE node_folders (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    node_id    INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    folder_id  TEXT NOT NULL CHECK (length(folder_id) = 16 AND folder_id NOT GLOB '*[^0-9a-f]*'),
    label      TEXT NOT NULL CHECK (length(label) BETWEEN 1 AND 256),
    writable   INTEGER NOT NULL CHECK (writable IN (0, 1)),
    shared_at  INTEGER NOT NULL,
    UNIQUE (node_id, folder_id)
) STRICT;

CREATE INDEX node_folders_user ON node_folders (user_id, node_id);

CREATE TRIGGER node_folders_node_removed AFTER UPDATE OF removed_at ON nodes
WHEN NEW.removed_at IS NOT NULL AND OLD.removed_at IS NULL
BEGIN
    DELETE FROM node_folders WHERE node_id = NEW.id;
END;

CREATE TRIGGER node_folders_last_grant_removed AFTER DELETE ON node_workspaces
WHEN NOT EXISTS (SELECT 1 FROM node_workspaces WHERE node_id = OLD.node_id)
BEGIN
    DELETE FROM node_folders WHERE node_id = OLD.node_id;
END;
