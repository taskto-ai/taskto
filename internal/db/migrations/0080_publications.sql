-- Publications: a snapshot of a document behind a random link (docs/publishing.md).

ALTER TABLE workspaces ADD COLUMN public_links TEXT NOT NULL DEFAULT 'off' CHECK (public_links IN ('off', 'on'));

CREATE TABLE publications (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id     INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    space_id         INTEGER NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
    space_generation INTEGER NOT NULL,
    kind             TEXT NOT NULL CHECK (kind IN ('document', 'app_form')),
    subject          TEXT NOT NULL CHECK (length(subject) BETWEEN 1 AND 1024),
    token_hash       TEXT NOT NULL UNIQUE,
    token_hint       TEXT NOT NULL,
    token_sealed     BLOB,
    access           TEXT NOT NULL DEFAULT 'public' CHECK (access IN ('public', 'password', 'team')),
    title            TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    created_by       INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    revoked_at       TEXT,
    revoked_by       INTEGER REFERENCES users (id) ON DELETE SET NULL,
    views            INTEGER NOT NULL DEFAULT 0,
    CHECK ((revoked_at IS NULL) OR token_sealed IS NULL)
) STRICT;

CREATE UNIQUE INDEX publications_one_live ON publications (space_id, space_generation, kind, subject) WHERE revoked_at IS NULL;
CREATE INDEX publications_by_workspace ON publications (workspace_id) WHERE revoked_at IS NULL;

CREATE TABLE document_removals (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    space_id         INTEGER NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
    space_generation INTEGER NOT NULL,
    path             TEXT NOT NULL
) STRICT;

CREATE INDEX document_removals_by_path ON document_removals (space_id, space_generation, path, id);

CREATE TABLE publication_snapshots (
    publication_id INTEGER PRIMARY KEY REFERENCES publications (id) ON DELETE CASCADE,
    content        TEXT NOT NULL CHECK (length(CAST(content AS BLOB)) <= 1048576),
    source_version TEXT NOT NULL,
    taken_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    removal_seq    INTEGER NOT NULL
) STRICT;
