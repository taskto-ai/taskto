-- The setup checklist gains an optional step, starter_pack (internal/checklist): whether it is done is
-- worked out from the starter packs' ledger and never stored, but an admin may skip it like any other
-- step, so setup_checklist_skipped must accept its name. SQLite cannot change a CHECK, so the table is
-- rebuilt with every row kept. Nothing else about the table changes: rows go with the workspace, and the
-- person who skipped a step is only remembered while their account is.
CREATE TABLE setup_checklist_skipped_new (
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    item         TEXT NOT NULL CHECK (item IN ('invite', 'provider', 'space', 'app', 'starter_pack', 'email', 'backups')),
    skipped_by   INTEGER REFERENCES users (id) ON DELETE SET NULL,
    skipped_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (workspace_id, item)
) STRICT, WITHOUT ROWID;

INSERT INTO setup_checklist_skipped_new (workspace_id, item, skipped_by, skipped_at)
    SELECT workspace_id, item, skipped_by, skipped_at FROM setup_checklist_skipped;
DROP TABLE setup_checklist_skipped;
ALTER TABLE setup_checklist_skipped_new RENAME TO setup_checklist_skipped;
