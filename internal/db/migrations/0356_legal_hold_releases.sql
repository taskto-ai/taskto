-- Releasing a legal hold lets the sweeps take what it covered, and what they may take first is
-- bounded by what the admin was shown. A released hold gets one row: the moment of the release
-- (as_of, the same stamp as the hold's released_at) and the time before which what it covered may
-- go in the first sweep (deleted_before: the release's moment minus the window that applied then).
-- What the hold covered and is newer than that stays held until a sweep of its kind ran to its end,
-- which sets ended_at; the next sweep then takes it by the window alone. The row stays as a ledger
-- row, like the hold: a delete is refused, and an INSERT that names the hold of a row cannot
-- replace it, since INSERT OR REPLACE would otherwise delete that row without firing the delete
-- trigger. Only the end of the pass is ever written to a row.
CREATE TABLE legal_hold_releases (
    hold_id INTEGER PRIMARY KEY REFERENCES legal_holds (id) ON DELETE CASCADE,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    as_of TEXT NOT NULL CHECK (as_of GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    deleted_before TEXT NOT NULL CHECK (deleted_before GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    ended_at TEXT CHECK (ended_at IS NULL OR ended_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    CHECK (deleted_before <= as_of),
    CHECK (ended_at IS NULL OR ended_at >= as_of)
) STRICT;

CREATE INDEX legal_hold_releases_pending ON legal_hold_releases (workspace_id) WHERE ended_at IS NULL;

CREATE TRIGGER legal_hold_releases_new_hold BEFORE INSERT ON legal_hold_releases
WHEN EXISTS (SELECT 1 FROM legal_hold_releases WHERE hold_id = NEW.hold_id)
BEGIN
    SELECT RAISE(ABORT, 'a legal hold is released once and its row is never replaced');
END;

CREATE TRIGGER legal_hold_releases_of_a_release BEFORE INSERT ON legal_hold_releases
WHEN NEW.ended_at IS NOT NULL OR NOT EXISTS (
    SELECT 1 FROM legal_holds
    WHERE id = NEW.hold_id AND workspace_id = NEW.workspace_id AND released_at = NEW.as_of
)
BEGIN
    SELECT RAISE(ABORT, 'a release row belongs to a released hold of the workspace, at the moment of its release');
END;

CREATE TRIGGER legal_hold_releases_kept BEFORE DELETE ON legal_hold_releases
WHEN EXISTS (SELECT 1 FROM workspaces WHERE id = OLD.workspace_id)
BEGIN
    SELECT RAISE(ABORT, 'a release row is kept with the ledger of its hold');
END;

CREATE TRIGGER legal_hold_releases_only_the_end BEFORE UPDATE ON legal_hold_releases
WHEN NEW.hold_id IS NOT OLD.hold_id OR NEW.workspace_id IS NOT OLD.workspace_id
    OR NEW.as_of IS NOT OLD.as_of OR NEW.deleted_before IS NOT OLD.deleted_before
    OR OLD.ended_at IS NOT NULL OR NEW.ended_at IS NULL
BEGIN
    SELECT RAISE(ABORT, 'a release row only gets the end of the sweep that ran to its end, once');
END;
