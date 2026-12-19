-- A workspace's connection to the directory it pulls people from (docs/directory-sync.md): the
-- admin's own Google Cloud OAuth client and the refresh token its consent gave, both sealed with
-- serverkey and bound to the row, and what the last pull did. At most one connection per workspace.
-- connection_id is random and not secret; a change names the one the admin saw, so two admins
-- can't undo each other unseen. last_occurrence is the scheduler occurrence whose outcome is
-- recorded, so a retried occurrence that already finished does nothing again; last_error is a
-- closed list of codes, never provider text.
CREATE TABLE directory_connections (
    workspace_id         INTEGER PRIMARY KEY REFERENCES workspaces (id) ON DELETE CASCADE,
    provider             TEXT NOT NULL CHECK (provider IN ('google')),
    connection_id        TEXT NOT NULL CHECK (length(connection_id) BETWEEN 1 AND 64),
    client_id            TEXT NOT NULL CHECK (length(client_id) BETWEEN 1 AND 256),
    sealed_client_secret BLOB NOT NULL,
    sealed_refresh_token BLOB NOT NULL,
    connected_by         INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_at           TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at           TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    last_occurrence      TEXT NOT NULL DEFAULT '',
    last_run_at          TEXT,
    last_outcome         TEXT CHECK (last_outcome IS NULL OR last_outcome IN ('ok', 'failed')),
    last_error           TEXT CHECK (last_error IS NULL OR last_error IN
        ('consent_revoked', 'directory_refused', 'unreachable', 'empty_directory', 'removals_held', 'incomplete', 'timed_out', 'unexpected')),
    users_created        INTEGER NOT NULL DEFAULT 0 CHECK (users_created >= 0),
    users_updated        INTEGER NOT NULL DEFAULT 0 CHECK (users_updated >= 0),
    users_deactivated    INTEGER NOT NULL DEFAULT 0 CHECK (users_deactivated >= 0),
    users_removed        INTEGER NOT NULL DEFAULT 0 CHECK (users_removed >= 0),
    users_skipped        INTEGER NOT NULL DEFAULT 0 CHECK (users_skipped >= 0)
) STRICT;
