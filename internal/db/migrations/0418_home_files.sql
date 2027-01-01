CREATE TABLE home_built_ins_next (
    workspace_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('conversations', 'knowledge', 'boards', 'resume', 'files')),
    PRIMARY KEY (workspace_id, user_id, kind),
    FOREIGN KEY (workspace_id, user_id) REFERENCES memberships (workspace_id, user_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

INSERT INTO home_built_ins_next SELECT workspace_id, user_id, kind FROM home_built_ins;
DROP TABLE home_built_ins;
ALTER TABLE home_built_ins_next RENAME TO home_built_ins;
