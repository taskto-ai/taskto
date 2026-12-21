-- The ledger of the starter packs an admin applied to a workspace (docs/starter-packs.md). A row of
-- starter_pack_applications is one apply: which bundled pack and version, in which language, who and
-- when, whether it is still running or finished, and the counts of what it made. A row of
-- starter_pack_items is one item of a pack that exists in the workspace: its key in the pack, its kind,
-- and the id of the object it made, with the generation of the space the object is in (or is, for a
-- space and a glossary), which no space has twice. There is one row per workspace, pack and item key, so
-- applying a pack again finds what it made and makes nothing twice. Both tables hold ids, keys and counts
-- only: no name, text or glossary term. Neither names its objects by a foreign key, so an object that is
-- archived or deleted afterwards leaves its ledger row, which says "removed" and never lets the item be made
-- again. The admin who applied is cleared when the account is purged; nothing else changes after a finished
-- apply, and a row goes only with its workspace.
CREATE TABLE starter_pack_applications (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    pack_id TEXT NOT NULL CHECK (length(pack_id) BETWEEN 1 AND 40),
    pack_version INTEGER NOT NULL CHECK (pack_version >= 1),
    locale TEXT NOT NULL CHECK (locale IN ('en', 'pt-BR')),
    applied_by INTEGER REFERENCES users (id) ON DELETE SET NULL,
    state TEXT NOT NULL CHECK (state IN ('running', 'finished')),
    started_at TEXT NOT NULL CHECK (started_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    finished_at TEXT CHECK (finished_at IS NULL OR finished_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    spaces INTEGER NOT NULL DEFAULT 0 CHECK (spaces BETWEEN 0 AND 1000),
    boards INTEGER NOT NULL DEFAULT 0 CHECK (boards BETWEEN 0 AND 1000),
    glossaries INTEGER NOT NULL DEFAULT 0 CHECK (glossaries BETWEEN 0 AND 1000),
    skills INTEGER NOT NULL DEFAULT 0 CHECK (skills BETWEEN 0 AND 1000),
    apps INTEGER NOT NULL DEFAULT 0 CHECK (apps BETWEEN 0 AND 1000),
    CHECK ((state = 'finished') = (finished_at IS NOT NULL))
) STRICT;

CREATE INDEX starter_pack_applications_by_pack ON starter_pack_applications (workspace_id, pack_id);

CREATE TABLE starter_pack_items (
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    pack_id TEXT NOT NULL CHECK (length(pack_id) BETWEEN 1 AND 40),
    item_key TEXT NOT NULL CHECK (length(item_key) BETWEEN 1 AND 60),
    kind TEXT NOT NULL CHECK (kind IN ('space', 'board', 'glossary', 'skill', 'app')),
    object_id INTEGER NOT NULL,
    object_generation INTEGER,
    application_id INTEGER NOT NULL REFERENCES starter_pack_applications (id) ON DELETE CASCADE,
    created_at TEXT NOT NULL CHECK (created_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z'),
    PRIMARY KEY (workspace_id, pack_id, item_key),
    CHECK ((kind = 'skill') = (object_generation IS NULL))
) STRICT;

CREATE INDEX starter_pack_items_by_application ON starter_pack_items (application_id);

CREATE TRIGGER starter_pack_items_of_the_application BEFORE INSERT ON starter_pack_items
WHEN NOT EXISTS (
    SELECT 1 FROM starter_pack_applications
    WHERE id = NEW.application_id AND workspace_id = NEW.workspace_id AND pack_id = NEW.pack_id
)
BEGIN
    SELECT RAISE(ABORT, 'an item of a starter pack belongs to an application of the same workspace and pack');
END;

CREATE TRIGGER starter_pack_items_not_replaced BEFORE INSERT ON starter_pack_items
WHEN EXISTS (
    SELECT 1 FROM starter_pack_items
    WHERE workspace_id = NEW.workspace_id AND pack_id = NEW.pack_id AND item_key = NEW.item_key
)
BEGIN
    SELECT RAISE(ABORT, 'a ledger row of a starter pack is never replaced');
END;

CREATE TRIGGER starter_pack_items_immutable BEFORE UPDATE ON starter_pack_items
BEGIN
    SELECT RAISE(ABORT, 'a ledger row of a starter pack is never changed');
END;

CREATE TRIGGER starter_pack_items_kept BEFORE DELETE ON starter_pack_items
WHEN EXISTS (SELECT 1 FROM workspaces WHERE id = OLD.workspace_id)
BEGIN
    SELECT RAISE(ABORT, 'a ledger row of a starter pack goes only with its workspace');
END;

CREATE TRIGGER starter_pack_applications_not_replaced BEFORE INSERT ON starter_pack_applications
WHEN NEW.id IS NOT NULL AND EXISTS (SELECT 1 FROM starter_pack_applications WHERE id = NEW.id)
BEGIN
    SELECT RAISE(ABORT, 'an application of a starter pack is never replaced');
END;

CREATE TRIGGER starter_pack_applications_identity BEFORE UPDATE ON starter_pack_applications
WHEN NEW.id IS NOT OLD.id OR NEW.workspace_id IS NOT OLD.workspace_id OR NEW.pack_id IS NOT OLD.pack_id
    OR NEW.pack_version IS NOT OLD.pack_version OR NEW.locale IS NOT OLD.locale OR NEW.started_at IS NOT OLD.started_at
    OR (OLD.state = 'finished' AND (NEW.state IS NOT OLD.state OR NEW.finished_at IS NOT OLD.finished_at
        OR NEW.spaces IS NOT OLD.spaces OR NEW.boards IS NOT OLD.boards OR NEW.glossaries IS NOT OLD.glossaries
        OR NEW.skills IS NOT OLD.skills OR NEW.apps IS NOT OLD.apps))
    OR (NEW.applied_by IS NOT OLD.applied_by AND NEW.applied_by IS NOT NULL)
BEGIN
    SELECT RAISE(ABORT, 'an application of a starter pack finishes once and keeps who, what and when');
END;

CREATE TRIGGER starter_pack_applications_kept BEFORE DELETE ON starter_pack_applications
WHEN EXISTS (SELECT 1 FROM workspaces WHERE id = OLD.workspace_id)
BEGIN
    SELECT RAISE(ABORT, 'an application of a starter pack goes only with its workspace');
END;
