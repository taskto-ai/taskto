-- The record store's collections (docs/record-store.md). `declaration` also keeps removed,
-- not yet erased fields.
CREATE TABLE record_collections (
    id               INTEGER PRIMARY KEY,
    space_id         INTEGER NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
    space_generation INTEGER NOT NULL,
    app_id           INTEGER REFERENCES apps (id) ON DELETE CASCADE,
    name             TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 40),
    version          INTEGER NOT NULL CHECK (version >= 1),
    declaration      TEXT NOT NULL CHECK (json_valid(declaration) AND json_type(declaration) = 'object'),
    created_by       INTEGER REFERENCES users (id) ON DELETE SET NULL,
    created_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) STRICT;

CREATE UNIQUE INDEX record_collections_name
    ON record_collections (space_id, ifnull(app_id, 0), name);
CREATE INDEX record_collections_app ON record_collections (app_id) WHERE app_id IS NOT NULL;

-- An app's collection is in the app's space, and moves with the app.
CREATE TRIGGER record_collections_app_in_space
BEFORE INSERT ON record_collections
WHEN NEW.app_id IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM apps WHERE id = NEW.app_id AND space_id = NEW.space_id)
BEGIN
    SELECT RAISE(ABORT, 'an app''s collection belongs to the app''s space');
END;
CREATE TRIGGER record_collections_app_stays_in_space
BEFORE UPDATE OF space_id, app_id ON record_collections
WHEN NEW.app_id IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM apps WHERE id = NEW.app_id AND space_id = NEW.space_id)
BEGIN
    SELECT RAISE(ABORT, 'an app''s collection belongs to the app''s space');
END;
CREATE TRIGGER record_collections_follow_app
AFTER UPDATE OF space_id ON apps
WHEN NEW.space_id <> OLD.space_id
BEGIN
    UPDATE record_collections
       SET space_id = NEW.space_id,
           space_generation = (SELECT generation FROM spaces WHERE id = NEW.space_id)
     WHERE app_id = NEW.id;
END;

-- One row per declare, change and erase.
CREATE TABLE record_collection_history (
    id            INTEGER PRIMARY KEY,
    collection_id INTEGER NOT NULL REFERENCES record_collections (id) ON DELETE CASCADE,
    version       INTEGER NOT NULL,
    op            TEXT NOT NULL CHECK (op IN ('declare', 'change', 'erase')),
    field         TEXT CHECK ((op = 'erase') = (field IS NOT NULL)),
    declaration   TEXT NOT NULL CHECK (json_valid(declaration)),
    actor         INTEGER REFERENCES users (id) ON DELETE SET NULL,
    at            TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) STRICT;

CREATE INDEX record_collection_history_by_collection
    ON record_collection_history (collection_id, id);
