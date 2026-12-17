CREATE TABLE gallery_votes (
    workspace_id INTEGER NOT NULL,
    source TEXT NOT NULL CHECK (length(source) = 64),
    app TEXT NOT NULL CHECK (length(app) BETWEEN 1 AND 40),
    user_id INTEGER NOT NULL,
    PRIMARY KEY (workspace_id, source, app, user_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES memberships(workspace_id, user_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX gallery_votes_member ON gallery_votes(workspace_id,user_id);
