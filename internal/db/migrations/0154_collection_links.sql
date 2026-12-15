-- Public links to a record collection (docs/record-store.md, "Public links"): a live filter, not a
-- copy. They share internal/publish's tokens, limits and the workspace's public_links switch, but
-- live in a table of their own: SQLite can't widen the publications kind's CHECK in place, and
-- rebuilding that table would cascade into what points at it. `spec` is the link's filter and
-- field list, which the maker approved; the token is kept as a keyed hash and sealed, as a
-- publication's is. Ids are never given twice.
CREATE TABLE collection_links (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id     INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    space_id         INTEGER NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
    space_generation INTEGER NOT NULL,
    collection_id    INTEGER NOT NULL REFERENCES record_collections (id) ON DELETE CASCADE,
    title            TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    spec             TEXT NOT NULL CHECK (json_valid(spec) AND json_type(spec) = 'object'),
    token_hash       TEXT NOT NULL UNIQUE,
    token_hint       TEXT NOT NULL,
    token_sealed     BLOB,
    created_by       INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    revoked_at       TEXT,
    revoked_by       INTEGER REFERENCES users (id) ON DELETE SET NULL,
    views            INTEGER NOT NULL DEFAULT 0,
    CHECK ((revoked_at IS NULL) OR token_sealed IS NULL)
) STRICT;

CREATE INDEX collection_links_by_space ON collection_links (space_id, space_generation) WHERE revoked_at IS NULL;
CREATE INDEX collection_links_by_collection ON collection_links (collection_id);
