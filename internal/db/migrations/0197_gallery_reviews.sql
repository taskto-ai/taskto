CREATE TABLE gallery_reviews (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    author INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN ('app','skill')),
    source_id INTEGER NOT NULL,
    version INTEGER NOT NULL CHECK (version > 0),
    package TEXT NOT NULL CHECK (json_valid(package)),
    state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','approved','refused')),
    reviewer INTEGER REFERENCES users(id) ON DELETE SET NULL,
    message TEXT NOT NULL DEFAULT '',
    CHECK (reviewer IS NULL OR reviewer <> author),
    UNIQUE (workspace_id, author, kind, source_id, version)
) STRICT;

CREATE UNIQUE INDEX gallery_pending_review ON gallery_reviews(workspace_id,author,kind,source_id)
    WHERE state = 'pending';
CREATE INDEX gallery_inbox ON gallery_reviews(workspace_id,kind,id);
CREATE TRIGGER gallery_reviews_leave AFTER DELETE ON memberships BEGIN
    DELETE FROM gallery_reviews WHERE workspace_id = OLD.workspace_id AND author = OLD.user_id;
END;
