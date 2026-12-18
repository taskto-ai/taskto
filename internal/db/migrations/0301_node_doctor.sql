-- The last doctor report a paired computer sent: a closed list of check names, each with one of
-- four states, and the time the server read it. The server keeps only what it validated against
-- those lists, and only the latest per computer. The row ends with the computer's removal.
CREATE TABLE node_doctor (
    node_id INTEGER PRIMARY KEY REFERENCES nodes (id) ON DELETE CASCADE,
    checks  TEXT NOT NULL CHECK (json_valid(checks) AND json_type(checks) = 'array' AND length(checks) <= 4096),
    read_at INTEGER NOT NULL
) STRICT;

CREATE TRIGGER node_doctor_node_removed AFTER UPDATE OF removed_at ON nodes
WHEN NEW.removed_at IS NOT NULL AND OLD.removed_at IS NULL
BEGIN
    DELETE FROM node_doctor WHERE node_id = NEW.id;
END;
