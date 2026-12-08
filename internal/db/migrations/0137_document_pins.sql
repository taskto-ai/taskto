CREATE TABLE document_pins (
    workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    space_id INTEGER NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
    space_generation INTEGER NOT NULL,
    path TEXT NOT NULL CHECK (length(path) BETWEEN 1 AND 1024),
    removal_seq INTEGER NOT NULL,
    PRIMARY KEY (space_id, space_generation, path)
) STRICT;
