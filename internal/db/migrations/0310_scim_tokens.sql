-- A workspace's SCIM token (docs/scim.md): at most one per workspace, sealed with the server key
-- and bound to its workspace, so a row copied to another workspace never opens. It authenticates
-- the SCIM routes only.
CREATE TABLE scim_tokens (
    workspace_id INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
    sealed BLOB NOT NULL CHECK (length(sealed) > 0),
    created_at TEXT NOT NULL,
    rotated_at TEXT
);
