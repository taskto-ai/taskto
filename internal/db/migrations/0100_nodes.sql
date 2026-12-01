-- Pairing data is inert until a server explicitly wires the nodes service.
CREATE TABLE node_pairings (
    code_hash BLOB PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    identity TEXT NOT NULL,
    expires_at INTEGER NOT NULL,
    used_at INTEGER
) STRICT;
CREATE INDEX node_pairings_owner ON node_pairings(user_id, expires_at);
CREATE TABLE nodes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    identity TEXT NOT NULL,
    credential_hash BLOB NOT NULL UNIQUE,
    name TEXT NOT NULL,
    os TEXT NOT NULL,
    version TEXT NOT NULL,
    address TEXT NOT NULL,
    phrase TEXT NOT NULL,
    expires_at INTEGER NOT NULL,
    confirmed_at INTEGER,
    removed_at INTEGER,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) STRICT;
CREATE TABLE node_workspaces (
    node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    workspace_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL,
    PRIMARY KEY (node_id, workspace_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES memberships(workspace_id, user_id) ON DELETE CASCADE
) STRICT;
