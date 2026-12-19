-- A workspace's SCIM token (docs/scim.md): at most one per workspace, sealed with the server key
-- and bound to its workspace, so a row copied to another workspace never opens. It authenticates
-- the SCIM routes only. token_id names the current token without revealing it: a random value
-- made with each token, so an admin's change names the token they saw and is refused when it was
-- replaced, revoked or made anew since.
CREATE TABLE scim_tokens (
    workspace_id INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
    token_id TEXT NOT NULL CHECK (length(token_id) = 16),
    sealed BLOB NOT NULL CHECK (length(sealed) > 0),
    created_at TEXT NOT NULL,
    rotated_at TEXT
);
