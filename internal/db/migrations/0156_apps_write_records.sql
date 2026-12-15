-- The apps write their records in the record store (internal/recordstore/apps.go) from this
-- release on; 0155 moved what app_rows held.
--
-- Every table that referred to app_rows (id) refers to records (id) instead, with the same
-- action on delete. SQLite can't change a foreign key in place, so each is rebuilt as 0097
-- did: the new tables refer to each other's new names, take every row in order, keep their
-- AUTOINCREMENT counters, and the old ones are dropped children first, so that no delete
-- action reaches a new table. integration_refs' own children are set aside in temporary
-- tables meanwhile, since dropping the old integration_refs deletes theirs.
--
-- app_rows and app_row_history stay, read-only, as app_rows_moved and app_row_history_moved
-- for one release. A copy may be deleted once the store no longer holds its record: the
-- retention sweep removes a purged record's copies with it, so a deleted record outlives its
-- window in neither place. Their names become views of the apps' collections, which the apps read
-- until they read through the store, and which turn a test's write into the store's.
--
-- Every app gets its collection when it is made, and the search queue follows the records.
--
-- An app's history was never rewritten (app_row_history's triggers, 0023, 0049, 0102,
-- 0108): its entries in record_history keep that rule. Only what a deleted account or
-- publication does is allowed, clearing its column; the history is still deleted with its
-- record by the retention sweep and the cap on revisions. Likewise an app's record never
-- leaves its app's collection and its version never goes back (app_rows_fixed_app,
-- app_rows_revision_forward).

DROP TRIGGER search_rows_added;
DROP TRIGGER search_rows_changed;
DROP TRIGGER search_apps_released;
DROP TRIGGER search_apps_archived;
DROP TRIGGER search_records_fts_delete;

CREATE TEMP TABLE kept_ref_attempts AS SELECT * FROM integration_ref_attempts;
CREATE TEMP TABLE kept_ref_duplicates AS SELECT * FROM integration_ref_duplicates;

CREATE TABLE app_operations_new (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    app_id       INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    user_id      INTEGER REFERENCES users (id) ON DELETE SET NULL,
    operation    TEXT NOT NULL,
    action       TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    record_id    INTEGER REFERENCES records (id) ON DELETE CASCADE,
    created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    UNIQUE (app_id, user_id, operation)
) STRICT;

CREATE TABLE app_effects_new (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    app_id         INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    operation_id   INTEGER NOT NULL REFERENCES app_operations_new (id) ON DELETE CASCADE,
    position       INTEGER NOT NULL CHECK (position >= 0),
    name           TEXT NOT NULL DEFAULT '',
    kind           TEXT NOT NULL CHECK (kind IN ('create_card', 'update_card', 'create_document', 'open_route', 'create_payment_link', 'run_agent', 'send_message')),
    record_id      INTEGER NOT NULL REFERENCES records (id) ON DELETE CASCADE,
    record_revision INTEGER NOT NULL,
    user_id        INTEGER REFERENCES users (id) ON DELETE SET NULL,
    acted_by_agent INTEGER NOT NULL DEFAULT 0 CHECK (acted_by_agent IN (0, 1)),
    acted_via      TEXT,
    action_kind    TEXT NOT NULL CHECK (action_kind IN ('insert', 'update')),
    payload        TEXT NOT NULL CHECK (json_valid(payload) AND json_type(payload) = 'object'),
    state          TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'running', 'done', 'failed')),
    attempts       INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    lease          INTEGER NOT NULL DEFAULT 0 CHECK (lease >= 0),
    next_attempt_at TEXT NOT NULL,
    lease_until    TEXT,
    error_code     TEXT,
    error_params   TEXT CHECK (error_params IS NULL OR json_valid(error_params)),
    result         TEXT CHECK (result IS NULL OR (json_valid(result) AND json_type(result) = 'object')),
    created_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    done_at        TEXT,
    UNIQUE (operation_id, position)
) STRICT;

CREATE TABLE app_effect_cards_new (
    app_id     INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    record_id  INTEGER NOT NULL REFERENCES records (id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    space_id   INTEGER NOT NULL,
    board_id   INTEGER NOT NULL,
    card_id    INTEGER NOT NULL,
    made_by    INTEGER NOT NULL,
    last_move  INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (app_id, record_id, name)
) STRICT;

CREATE TABLE app_attachments_new (
    id           TEXT PRIMARY KEY CHECK (length(id) = 32 AND id NOT GLOB '*[^0-9a-f]*'),
    app_id       INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    space_id     INTEGER NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
    field        TEXT NOT NULL,
    owner        INTEGER REFERENCES users (id) ON DELETE SET NULL,
    status       TEXT NOT NULL CHECK (status IN ('uploading', 'ready')),
    size         INTEGER NOT NULL CHECK (size >= 1),
    received     INTEGER NOT NULL DEFAULT 0 CHECK (received >= 0 AND received <= size),
    content_type TEXT,
    width        INTEGER,
    height       INTEGER,
    thumb_size   INTEGER,
    row_id       INTEGER REFERENCES records (id) ON DELETE CASCADE,
    attached_at  TEXT,
    created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    kind         TEXT NOT NULL DEFAULT 'attachment' CHECK (kind IN ('attachment', 'signature')),
    CHECK ((status = 'ready') = (content_type IS NOT NULL)),
    CHECK (row_id IS NULL OR status = 'ready')
) STRICT;

CREATE TABLE search_records_new (
    row_id      INTEGER PRIMARY KEY REFERENCES records (id) ON DELETE CASCADE,
    text_format INTEGER NOT NULL
) STRICT;

CREATE TABLE search_record_queue_new (
    row_id INTEGER PRIMARY KEY REFERENCES records (id) ON DELETE CASCADE
) STRICT;

CREATE TABLE integration_refs_new (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    token              TEXT NOT NULL UNIQUE CHECK (length(token) = 32),
    integration_id     INTEGER NOT NULL REFERENCES integrations (id),
    app_id             INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    record_id          INTEGER NOT NULL REFERENCES records (id) ON DELETE CASCADE,
    slot               TEXT NOT NULL,
    effect_id          INTEGER UNIQUE REFERENCES app_effects_new (id) ON DELETE SET NULL,
    provider_object_id TEXT,
    url                TEXT,
    amount_minor       INTEGER NOT NULL CHECK (amount_minor > 0),
    currency           TEXT NOT NULL CHECK (length(currency) = 3),
    key_seq            INTEGER NOT NULL DEFAULT 0 CHECK (key_seq >= 0),
    account_id         TEXT NOT NULL DEFAULT '',
    account_mode       TEXT NOT NULL DEFAULT '',
    success_url        TEXT NOT NULL DEFAULT '',
    cancel_url         TEXT NOT NULL DEFAULT '',
    state              TEXT NOT NULL DEFAULT 'creating' CHECK (state IN ('creating', 'open', 'paid', 'expired', 'failed', 'refunded')),
    created_at         TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    settled_at         TEXT,
    next_poll_at       TEXT,
    polls              INTEGER NOT NULL DEFAULT 0 CHECK (polls >= 0),
    paid_object_id     TEXT CHECK (paid_object_id IS NULL OR length(paid_object_id) BETWEEN 1 AND 255),
    payment_id         TEXT CHECK (payment_id IS NULL OR length(payment_id) BETWEEN 1 AND 255),
    amount_field       TEXT NOT NULL DEFAULT '',
    currency_field     TEXT NOT NULL DEFAULT '',
    slot_effect_id     INTEGER,
    link_expired_at    TEXT,
    paid_link_id       TEXT,
    UNIQUE (integration_id, provider_object_id)
) STRICT;

CREATE TABLE app_payment_link_latest_new (
    app_id    INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    record_id INTEGER NOT NULL REFERENCES records (id) ON DELETE CASCADE,
    field     TEXT NOT NULL,
    effect_id INTEGER NOT NULL,
    PRIMARY KEY (app_id, record_id, field)
) STRICT;

CREATE TABLE app_message_receipts_new (
    app_id              INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    integration_id      INTEGER NOT NULL REFERENCES integrations (id) ON DELETE CASCADE,
    provider_message_id TEXT NOT NULL CHECK (length(provider_message_id) BETWEEN 1 AND 255),
    row_id              INTEGER NOT NULL REFERENCES records (id) ON DELETE CASCADE,
    channel             TEXT NOT NULL CHECK (channel IN ('email', 'whatsapp', 'instagram')),
    reply_to            TEXT NOT NULL CHECK (length(reply_to) BETWEEN 1 AND 320),
    subject             TEXT CHECK (subject IS NULL OR length(CAST(subject AS BLOB)) <= 998),
    PRIMARY KEY (app_id, integration_id, provider_message_id)
) STRICT;

CREATE TABLE integration_sends_new (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    integration_id      INTEGER REFERENCES integrations (id) ON DELETE SET NULL,
    app_id              INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    record_id           INTEGER NOT NULL REFERENCES records (id) ON DELETE CASCADE,
    effect_id           INTEGER UNIQUE REFERENCES app_effects_new (id) ON DELETE SET NULL,
    state               TEXT NOT NULL CHECK (state IN ('sending', 'sent', 'unknown', 'failed')),
    provider_message_id TEXT,
    created_at          TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    ended_at            TEXT,
    completed           INTEGER NOT NULL DEFAULT 0 CHECK (completed IN (0, 1)),
    completed_field     TEXT CHECK (completed_field IS NULL OR (completed = 1 AND state = 'sent' AND completed_field <> '')),
    CHECK ((state = 'sending' AND ended_at IS NULL AND provider_message_id IS NULL) OR
           (state = 'sent' AND ended_at IS NOT NULL) OR
           (state IN ('unknown', 'failed') AND ended_at IS NOT NULL AND provider_message_id IS NULL))
) STRICT;

INSERT INTO app_operations_new SELECT * FROM app_operations ORDER BY id;
INSERT INTO app_effects_new SELECT * FROM app_effects ORDER BY id;
INSERT INTO app_effect_cards_new SELECT * FROM app_effect_cards;
INSERT INTO app_attachments_new SELECT * FROM app_attachments;
INSERT INTO search_records_new SELECT * FROM search_records;
INSERT INTO search_record_queue_new SELECT * FROM search_record_queue;
INSERT INTO integration_refs_new SELECT * FROM integration_refs ORDER BY id;
INSERT INTO app_payment_link_latest_new SELECT * FROM app_payment_link_latest;
INSERT INTO app_message_receipts_new SELECT * FROM app_message_receipts;
INSERT INTO integration_sends_new SELECT * FROM integration_sends ORDER BY id;

DELETE FROM sqlite_sequence WHERE name IN ('app_operations_new', 'app_effects_new', 'integration_refs_new', 'integration_sends_new');
INSERT INTO sqlite_sequence (name, seq)
SELECT name || '_new', seq FROM sqlite_sequence
 WHERE name IN ('app_operations', 'app_effects', 'integration_refs', 'integration_sends');

DROP TABLE integration_sends;
DROP TABLE integration_refs;
DROP TABLE app_effects;
DROP TABLE app_operations;
DROP TABLE app_effect_cards;
DROP TABLE app_attachments;
DROP TABLE search_records;
DROP TABLE search_record_queue;
DROP TABLE app_payment_link_latest;
DROP TABLE app_message_receipts;

ALTER TABLE app_operations_new RENAME TO app_operations;
ALTER TABLE app_effects_new RENAME TO app_effects;
ALTER TABLE app_effect_cards_new RENAME TO app_effect_cards;
ALTER TABLE app_attachments_new RENAME TO app_attachments;
ALTER TABLE search_records_new RENAME TO search_records;
ALTER TABLE search_record_queue_new RENAME TO search_record_queue;
ALTER TABLE integration_refs_new RENAME TO integration_refs;
ALTER TABLE app_payment_link_latest_new RENAME TO app_payment_link_latest;
ALTER TABLE app_message_receipts_new RENAME TO app_message_receipts;
ALTER TABLE integration_sends_new RENAME TO integration_sends;

INSERT INTO integration_ref_attempts SELECT * FROM kept_ref_attempts;
INSERT INTO integration_ref_duplicates SELECT * FROM kept_ref_duplicates;
DROP TABLE kept_ref_attempts;
DROP TABLE kept_ref_duplicates;

CREATE INDEX app_operations_by_record ON app_operations (record_id) WHERE record_id IS NOT NULL;
CREATE INDEX app_effects_by_app ON app_effects (app_id, id DESC);
CREATE INDEX app_effects_by_record ON app_effects (record_id, id);
CREATE INDEX app_effects_due ON app_effects (next_attempt_at) WHERE state IN ('pending', 'running');
CREATE INDEX app_effect_cards_by_record ON app_effect_cards (record_id);
CREATE INDEX app_attachments_by_app ON app_attachments (app_id, owner);
CREATE INDEX app_attachments_by_row ON app_attachments (row_id);
CREATE INDEX app_attachments_by_space ON app_attachments (space_id);
CREATE INDEX app_attachments_orphans ON app_attachments (updated_at) WHERE row_id IS NULL;
CREATE INDEX integration_refs_by_app ON integration_refs (app_id);
CREATE UNIQUE INDEX integration_refs_by_payment ON integration_refs (integration_id, payment_id) WHERE payment_id IS NOT NULL;
CREATE INDEX integration_refs_by_poll ON integration_refs (next_poll_at) WHERE state = 'open';
CREATE INDEX integration_refs_by_record ON integration_refs (record_id);
CREATE INDEX app_payment_link_latest_by_record ON app_payment_link_latest (record_id);
CREATE INDEX app_message_receipts_by_row ON app_message_receipts (row_id);

CREATE TRIGGER app_attachments_attached_once
BEFORE UPDATE OF row_id ON app_attachments
WHEN OLD.row_id IS NOT NULL
BEGIN
    SELECT RAISE(ABORT, 'an attachment stays with the record it was attached to');
END;
CREATE TRIGGER app_attachments_fixed_app
BEFORE UPDATE OF app_id, field ON app_attachments
BEGIN
    SELECT RAISE(ABORT, 'an attachment cannot move to another app or field');
END;
CREATE TRIGGER app_attachments_fixed_owner
BEFORE UPDATE OF owner ON app_attachments
WHEN NEW.owner IS NOT NULL
BEGIN
    SELECT RAISE(ABORT, 'an attachment cannot change its uploader');
END;
CREATE TRIGGER search_records_fts_delete
AFTER DELETE ON search_records
BEGIN
    DELETE FROM search_record_fts WHERE rowid = OLD.row_id;
END;

ALTER TABLE app_rows RENAME TO app_rows_moved;
ALTER TABLE app_row_history RENAME TO app_row_history_moved;

DROP TRIGGER app_rows_moved_delete;
DROP TRIGGER app_row_history_moved_delete;

CREATE TRIGGER app_rows_moved_delete
BEFORE DELETE ON app_rows_moved
WHEN EXISTS (SELECT 1 FROM apps WHERE id = OLD.app_id)
 AND EXISTS (SELECT 1 FROM records WHERE id = OLD.id)
BEGIN
    SELECT RAISE(ABORT, 'the apps'' records moved to the record store');
END;

CREATE TRIGGER app_row_history_moved_delete
BEFORE DELETE ON app_row_history_moved
WHEN EXISTS (SELECT 1 FROM apps WHERE id = OLD.app_id)
 AND EXISTS (SELECT 1 FROM records WHERE id = OLD.row_id)
BEGIN
    SELECT RAISE(ABORT, 'the apps'' records moved to the record store');
END;

CREATE VIEW app_rows AS
SELECT r.id, c.app_id, r.data, r.created_at, r.created_by, r.updated_at, r.updated_by,
       r.version AS revision,
       r.created_via IS 'agent' AS created_by_agent, r.created_token AS created_via, r.created_action,
       r.updated_via IS 'agent' AS updated_by_agent, r.updated_token AS updated_via, r.updated_action,
       r.deleted_at, r.deleted_by,
       r.deleted_via IS 'agent' AS deleted_by_agent, r.deleted_token AS deleted_via, r.deleted_action,
       r.updated_system, r.created_system, r.updated_effect AS updated_agent_effect, r.created_publication
  FROM records r JOIN record_collections c ON c.id = r.collection_id
 WHERE c.app_id IS NOT NULL AND c.name = 'records';

CREATE VIEW app_row_history AS
SELECT h.id, c.app_id, h.record_id AS row_id, h.version AS revision,
       CASE h.op WHEN 'create' THEN 'insert' ELSE h.op END AS operation,
       h.data, h.at, h.actor, h.via IS 'agent' AS actor_agent, h.token AS actor_via, h.action,
       h.synthetic, h.system AS actor_system, h.effect AS actor_agent_effect, h.publication AS actor_publication
  FROM record_history h JOIN record_collections c ON c.id = h.collection_id
 WHERE c.app_id IS NOT NULL AND c.name = 'records';

CREATE TRIGGER app_rows_insert
INSTEAD OF INSERT ON app_rows
BEGIN
    INSERT INTO records (
        id, collection_id, data, declared, version, created_by, created_at, updated_by, updated_at,
        deleted_by, deleted_at, created_via, created_token, created_action, created_system, created_publication,
        updated_via, updated_token, updated_action, updated_system, updated_effect,
        deleted_via, deleted_token, deleted_action)
    SELECT NEW.id, c.id, NEW.data, c.version, coalesce(NEW.revision, 1),
           NEW.created_by, coalesce(NEW.created_at, strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
           NEW.updated_by, coalesce(NEW.updated_at, strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
           NEW.deleted_by, NEW.deleted_at,
           CASE WHEN NEW.created_by_agent THEN 'agent' ELSE 'app' END,
           nullif(NEW.created_via, ''), nullif(NEW.created_action, ''), NEW.created_system, NEW.created_publication,
           CASE WHEN NEW.updated_by_agent THEN 'agent' ELSE 'app' END,
           nullif(NEW.updated_via, ''), nullif(NEW.updated_action, ''), NEW.updated_system, NEW.updated_agent_effect,
           CASE WHEN NEW.deleted_at IS NULL THEN NULL WHEN NEW.deleted_by_agent THEN 'agent' ELSE 'app' END,
           CASE WHEN NEW.deleted_at IS NOT NULL THEN nullif(NEW.deleted_via, '') END,
           CASE WHEN NEW.deleted_at IS NOT NULL THEN nullif(NEW.deleted_action, '') END
      FROM record_collections c
     WHERE c.app_id = NEW.app_id AND c.name = 'records';
END;

CREATE TRIGGER app_rows_update
INSTEAD OF UPDATE ON app_rows
BEGIN
    UPDATE records
       SET data = NEW.data, version = NEW.revision,
           created_by = NEW.created_by, created_at = NEW.created_at,
           updated_by = NEW.updated_by, updated_at = NEW.updated_at,
           deleted_by = NEW.deleted_by, deleted_at = NEW.deleted_at,
           created_via = CASE WHEN NEW.created_by_agent THEN 'agent' ELSE 'app' END,
           created_token = nullif(NEW.created_via, ''), created_action = nullif(NEW.created_action, ''),
           created_system = NEW.created_system, created_publication = NEW.created_publication,
           updated_via = CASE WHEN NEW.updated_by_agent THEN 'agent' ELSE 'app' END,
           updated_token = nullif(NEW.updated_via, ''), updated_action = nullif(NEW.updated_action, ''),
           updated_system = NEW.updated_system, updated_effect = NEW.updated_agent_effect,
           deleted_via = CASE WHEN NEW.deleted_at IS NULL THEN NULL WHEN NEW.deleted_by_agent THEN 'agent' ELSE 'app' END,
           deleted_token = CASE WHEN NEW.deleted_at IS NOT NULL THEN nullif(NEW.deleted_via, '') END,
           deleted_action = CASE WHEN NEW.deleted_at IS NOT NULL THEN nullif(NEW.deleted_action, '') END
     WHERE id = OLD.id;
END;

CREATE TRIGGER app_rows_delete
INSTEAD OF DELETE ON app_rows
BEGIN
    DELETE FROM record_history WHERE record_id = OLD.id;
    DELETE FROM records WHERE id = OLD.id;
END;

CREATE TRIGGER app_row_history_delete
INSTEAD OF DELETE ON app_row_history
BEGIN
    DELETE FROM record_history WHERE id = OLD.id;
END;

CREATE TRIGGER apps_record_collection
AFTER INSERT ON apps
BEGIN
    INSERT INTO record_collections (space_id, space_generation, app_id, name, version, declaration, created_by, created_at, updated_at)
    SELECT NEW.space_id, s.generation, NEW.id, 'records', 1, '{"fields":{},"scope":"all"}', NEW.created_by, NEW.created_at, NEW.created_at
      FROM spaces s WHERE s.id = NEW.space_id;
    INSERT INTO record_collection_history (collection_id, version, op, declaration, actor, at)
    SELECT id, 1, 'declare', declaration, created_by, created_at
      FROM record_collections WHERE app_id = NEW.id AND name = 'records';
END;

CREATE TRIGGER search_app_records_added
AFTER INSERT ON records
WHEN EXISTS (SELECT 1 FROM record_collections c WHERE c.id = NEW.collection_id AND c.app_id IS NOT NULL AND c.name = 'records')
BEGIN
    INSERT OR IGNORE INTO search_record_queue (row_id) VALUES (NEW.id);
END;
CREATE TRIGGER search_app_records_changed
AFTER UPDATE OF data, deleted_at ON records
WHEN EXISTS (SELECT 1 FROM record_collections c WHERE c.id = NEW.collection_id AND c.app_id IS NOT NULL AND c.name = 'records')
BEGIN
    INSERT OR IGNORE INTO search_record_queue (row_id) VALUES (NEW.id);
END;
CREATE TRIGGER search_apps_released
AFTER UPDATE OF live_release ON apps
WHEN NEW.live_release IS NOT OLD.live_release
BEGIN
    INSERT OR IGNORE INTO search_record_queue (row_id) SELECT id FROM app_rows WHERE app_id = NEW.id;
END;
CREATE TRIGGER search_apps_archived
AFTER UPDATE OF archived_at ON apps
WHEN (NEW.archived_at IS NULL) IS NOT (OLD.archived_at IS NULL)
BEGIN
    INSERT OR IGNORE INTO search_record_queue (row_id) SELECT id FROM app_rows WHERE app_id = NEW.id;
END;

CREATE INDEX records_live_updated ON records (collection_id, updated_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX records_live_by_creator ON records (collection_id, created_by, id) WHERE deleted_at IS NULL;
CREATE INDEX records_deleted_in ON records (collection_id, deleted_at DESC) WHERE deleted_at IS NOT NULL;

CREATE TRIGGER record_history_apps_immutable
BEFORE UPDATE OF id, record_id, collection_id, op, data, version, via, at, token, action, system, effect, synthetic
ON record_history
WHEN EXISTS (SELECT 1 FROM record_collections c WHERE c.id = OLD.collection_id AND c.app_id IS NOT NULL AND c.name = 'records')
BEGIN
    SELECT RAISE(ABORT, 'an app''s record history is never rewritten');
END;

CREATE TRIGGER record_history_apps_people
BEFORE UPDATE OF created_by, actor ON record_history
WHEN ((NEW.created_by IS NOT NULL AND NEW.created_by IS NOT OLD.created_by)
   OR (NEW.actor IS NOT NULL AND NEW.actor IS NOT OLD.actor))
 AND EXISTS (SELECT 1 FROM record_collections c WHERE c.id = OLD.collection_id AND c.app_id IS NOT NULL AND c.name = 'records')
BEGIN
    SELECT RAISE(ABORT, 'an app''s record history is never rewritten');
END;

CREATE TRIGGER record_history_apps_publication
BEFORE UPDATE OF publication ON record_history
WHEN (NEW.publication IS NOT NULL OR OLD.publication IS NULL
      OR EXISTS (SELECT 1 FROM publications WHERE id = OLD.publication))
 AND EXISTS (SELECT 1 FROM record_collections c WHERE c.id = OLD.collection_id AND c.app_id IS NOT NULL AND c.name = 'records')
BEGIN
    SELECT RAISE(ABORT, 'an app''s record history is never rewritten');
END;

CREATE TRIGGER records_apps_fixed_collection
BEFORE UPDATE OF collection_id ON records
WHEN NEW.collection_id IS NOT OLD.collection_id
 AND EXISTS (SELECT 1 FROM record_collections c
              WHERE c.id IN (OLD.collection_id, NEW.collection_id) AND c.app_id IS NOT NULL AND c.name = 'records')
BEGIN
    SELECT RAISE(ABORT, 'an app''s record stays in its app');
END;

CREATE TRIGGER records_apps_version_forward
BEFORE UPDATE OF version ON records
WHEN NEW.version < OLD.version
 AND EXISTS (SELECT 1 FROM record_collections c WHERE c.id = OLD.collection_id AND c.app_id IS NOT NULL AND c.name = 'records')
BEGIN
    SELECT RAISE(ABORT, 'an app''s record version cannot go back');
END;
