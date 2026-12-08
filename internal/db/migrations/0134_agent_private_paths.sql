-- Paths a space hides from every agent (docs/cli-files.md). A mark on a path hides it and everything
-- under it, so the same rule serves a file and a folder; is_folder only says which the person marked.
-- A mark belongs to a space of one generation: it goes with the space, and a space that later has
-- the same ID never matches it (migration 0061).
CREATE TABLE agent_private_paths (
    space_id   INTEGER NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
    generation INTEGER NOT NULL,
    path       TEXT NOT NULL CHECK (length(path) BETWEEN 1 AND 1024),
    is_folder  INTEGER NOT NULL CHECK (is_folder IN (0, 1)),
    set_by     INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (space_id, generation, path)
) STRICT, WITHOUT ROWID;

CREATE TRIGGER agent_private_paths_generation
BEFORE INSERT ON agent_private_paths
WHEN NEW.generation IS NOT (SELECT generation FROM spaces WHERE id = NEW.space_id)
BEGIN
    SELECT RAISE(ABORT, 'a mark belongs to the generation its space has');
END;
