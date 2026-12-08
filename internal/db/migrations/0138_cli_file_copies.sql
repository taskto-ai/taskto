-- The working folders of CLI conversations (docs/cli-files.md): one row per conversation and space
-- the owner reads, with the commit its files were made from and the name of its folder under files/,
-- and a manifest of the files written there. The rows are the server's record of what it sent: nothing
-- the worker says about the folder is trusted. A row belongs to a space of one generation and has no
-- reference to the space, so a space that is removed leaves its row for the next turn (or the cleanup)
-- to find and to remove the folder; the rows go with the conversation, which goes with its owner.
-- A row is made before its files are sent and is ready only when they are written and the manifest
-- is stored, so a crash in between leaves a row whose folder is never saved, only sent again.
CREATE TABLE cli_file_copies (
    id              INTEGER PRIMARY KEY,
    conversation_id INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    space_id        INTEGER NOT NULL,
    generation      INTEGER NOT NULL,
    folder          TEXT NOT NULL CHECK (length(folder) BETWEEN 1 AND 255),
    base_commit     TEXT NOT NULL,
    ready           INTEGER NOT NULL DEFAULT 0 CHECK (ready IN (0, 1)),
    last_used      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    UNIQUE (conversation_id, space_id),
    UNIQUE (conversation_id, folder)
) STRICT;

CREATE INDEX cli_file_copies_by_use ON cli_file_copies (last_used);

CREATE TABLE cli_file_manifest (
    copy_id INTEGER NOT NULL REFERENCES cli_file_copies (id) ON DELETE CASCADE,
    path    TEXT NOT NULL CHECK (length(path) BETWEEN 1 AND 1024),
    version TEXT NOT NULL,
    sha256  TEXT NOT NULL,
    size    INTEGER NOT NULL CHECK (size >= 0),
    mtime   INTEGER NOT NULL,
    PRIMARY KEY (copy_id, path)
) STRICT, WITHOUT ROWID;
