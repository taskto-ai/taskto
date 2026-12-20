-- A legal hold stops the server's own deletion of what it covers: a shared space, named by its id
-- and its generation (which no space has twice, so a later space that gets the id back inherits
-- nothing), or a range of the workspace's audit log. It is deny-only: it grants no access and
-- shows nothing to anyone. A released hold stays as a ledger row, with who released it and when,
-- and no sweep deletes it. The label is a short name for the admins, kept only here and never in an
-- audit event. A space is not a foreign key on purpose: the ledger outlives the space it names.
-- placed_by and released_by become NULL when the account is purged, as for what a person made for
-- others. At most 200 holds of a workspace are in force at once.
CREATE TABLE legal_holds (
    id INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN ('space', 'audit_range')),
    space_id INTEGER,
    space_generation INTEGER,
    range_from TEXT,
    range_to TEXT,
    label TEXT NOT NULL DEFAULT '' CHECK (length(label) <= 80),
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    placed_by INTEGER REFERENCES users (id) ON DELETE SET NULL,
    released_at TEXT,
    released_by INTEGER REFERENCES users (id) ON DELETE SET NULL,
    CHECK (
        (kind = 'space' AND space_id IS NOT NULL AND space_generation IS NOT NULL AND range_from IS NULL AND range_to IS NULL)
        OR (kind = 'audit_range' AND space_id IS NULL AND space_generation IS NULL AND range_from IS NOT NULL
            AND (range_to IS NULL OR range_to > range_from))
    ),
    CHECK (released_by IS NULL OR released_at IS NOT NULL)
) STRICT;

CREATE INDEX legal_holds_workspace ON legal_holds (workspace_id, id);
CREATE INDEX legal_holds_space ON legal_holds (space_id, space_generation) WHERE released_at IS NULL AND kind = 'space';

CREATE TRIGGER legal_holds_bounded BEFORE INSERT ON legal_holds
WHEN (SELECT count(*) FROM legal_holds WHERE workspace_id = NEW.workspace_id AND released_at IS NULL) >= 200
BEGIN
    SELECT RAISE(ABORT, 'a workspace keeps at most 200 legal holds in force');
END;

CREATE TRIGGER legal_holds_ledger_kept BEFORE DELETE ON legal_holds
WHEN EXISTS (SELECT 1 FROM workspaces WHERE id = OLD.workspace_id)
BEGIN
    SELECT RAISE(ABORT, 'a legal hold is never deleted, only released');
END;

CREATE TRIGGER legal_holds_only_release BEFORE UPDATE ON legal_holds
WHEN NEW.id IS NOT OLD.id OR NEW.workspace_id IS NOT OLD.workspace_id OR NEW.kind IS NOT OLD.kind
    OR NEW.space_id IS NOT OLD.space_id OR NEW.space_generation IS NOT OLD.space_generation
    OR NEW.range_from IS NOT OLD.range_from OR NEW.range_to IS NOT OLD.range_to
    OR NEW.label IS NOT OLD.label OR NEW.created_at IS NOT OLD.created_at
    OR (OLD.released_at IS NOT NULL AND NEW.released_at IS NOT OLD.released_at)
BEGIN
    SELECT RAISE(ABORT, 'a legal hold can only be released, once');
END;
