-- An admin's request to delete a shared space. The space is archived when the request is made and
-- stays archived until it is cancelled or purged; purge_after is when the purge may start, never
-- before. The row names the space by its id and generation (which no space has twice, so a later
-- space that gets the id back inherits nothing) and is not a foreign key on purpose: the ledger
-- outlives the space it names. was_archived records whether the space was already archived when
-- the request came, so a cancel restores the state before it. At most one request per space and
-- generation is pending (state requested) at once. A cancelled or purged request is final; only
-- requested_by and cancelled_by may change afterwards, to NULL when the account is purged. Ids are
-- never given twice (AUTOINCREMENT), and an INSERT that names the id of a row is refused, since
-- INSERT OR REPLACE would otherwise delete that row without firing the delete trigger.
CREATE TABLE space_deletions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    space_id INTEGER NOT NULL,
    space_generation INTEGER NOT NULL,
    state TEXT NOT NULL DEFAULT 'requested' CHECK (state IN ('requested', 'cancelled', 'purged')),
    was_archived INTEGER NOT NULL CHECK (was_archived IN (0, 1)),
    requested_by INTEGER REFERENCES users (id) ON DELETE SET NULL,
    requested_at TEXT NOT NULL CHECK (requested_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    purge_after TEXT NOT NULL CHECK (purge_after GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    cancelled_at TEXT CHECK (cancelled_at IS NULL OR cancelled_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    cancelled_by INTEGER REFERENCES users (id) ON DELETE SET NULL,
    CHECK (purge_after > requested_at),
    CHECK ((state = 'cancelled') = (cancelled_at IS NOT NULL)),
    CHECK (cancelled_by IS NULL OR cancelled_at IS NOT NULL)
) STRICT;

CREATE INDEX space_deletions_workspace ON space_deletions (workspace_id, id);
CREATE INDEX space_deletions_space ON space_deletions (space_id, space_generation, id);
CREATE UNIQUE INDEX space_deletions_one_pending ON space_deletions (space_id, space_generation) WHERE state = 'requested';
CREATE INDEX space_deletions_due ON space_deletions (purge_after) WHERE state = 'requested';

CREATE TRIGGER space_deletions_new_id BEFORE INSERT ON space_deletions
WHEN NEW.id IS NOT NULL AND EXISTS (SELECT 1 FROM space_deletions WHERE id = NEW.id)
BEGIN
    SELECT RAISE(ABORT, 'a space deletion is never replaced');
END;

CREATE TRIGGER space_deletions_requested_first BEFORE INSERT ON space_deletions
WHEN NEW.state <> 'requested'
BEGIN
    SELECT RAISE(ABORT, 'a space deletion is requested, then cancelled or purged');
END;

CREATE TRIGGER space_deletions_ledger_kept BEFORE DELETE ON space_deletions
WHEN EXISTS (SELECT 1 FROM workspaces WHERE id = OLD.workspace_id)
BEGIN
    SELECT RAISE(ABORT, 'a space deletion is never deleted, only cancelled or purged');
END;

CREATE TRIGGER space_deletions_only_forward BEFORE UPDATE ON space_deletions
WHEN NEW.id IS NOT OLD.id OR NEW.workspace_id IS NOT OLD.workspace_id OR NEW.space_id IS NOT OLD.space_id
    OR NEW.space_generation IS NOT OLD.space_generation OR NEW.was_archived IS NOT OLD.was_archived
    OR NEW.requested_at IS NOT OLD.requested_at OR NEW.purge_after IS NOT OLD.purge_after
    OR (NEW.requested_by IS NOT OLD.requested_by AND NEW.requested_by IS NOT NULL)
    OR (NEW.cancelled_by IS NOT OLD.cancelled_by AND NEW.cancelled_by IS NOT NULL AND OLD.cancelled_at IS NOT NULL)
    OR (OLD.state <> 'requested' AND (NEW.state IS NOT OLD.state OR NEW.cancelled_at IS NOT OLD.cancelled_at))
BEGIN
    SELECT RAISE(ABORT, 'a space deletion can only go from requested to cancelled or purged, once');
END;

CREATE TRIGGER spaces_stay_archived_while_deleting BEFORE UPDATE OF archived_at ON spaces
WHEN OLD.archived_at IS NOT NULL AND NEW.archived_at IS NULL
    AND EXISTS (SELECT 1 FROM space_deletions WHERE space_id = OLD.id AND space_generation = OLD.generation AND state = 'requested')
BEGIN
    SELECT RAISE(ABORT, 'a shared space with a deletion requested stays archived until the request is cancelled');
END;
