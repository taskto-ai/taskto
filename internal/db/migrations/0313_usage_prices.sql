-- A workspace's price table for model usage, an admin's own figures. Every change is a new
-- version holding the whole table; an old version is never edited, so an estimate for a past
-- day keeps the prices that were valid then. Who saved a version is in the audit log, not here,
-- so deleting an account never touches a version. A price is in millionths of the currency's major
-- unit per million tokens, NULL where the admin set none.
CREATE TABLE usage_price_versions (
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    version INTEGER NOT NULL CHECK (version >= 1),
    currency TEXT NOT NULL CHECK (length(currency) = 3),
    effective_from TEXT NOT NULL CHECK (length(effective_from) = 10),
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (workspace_id, version)
) STRICT, WITHOUT ROWID;

CREATE TABLE usage_prices (
    workspace_id INTEGER NOT NULL,
    version INTEGER NOT NULL,
    engine TEXT NOT NULL CHECK (length(engine) BETWEEN 1 AND 64),
    model TEXT NOT NULL CHECK (length(model) BETWEEN 1 AND 256),
    input_micro INTEGER CHECK (input_micro IS NULL OR input_micro BETWEEN 0 AND 1000000000000),
    output_micro INTEGER CHECK (output_micro IS NULL OR output_micro BETWEEN 0 AND 1000000000000),
    cache_read_micro INTEGER CHECK (cache_read_micro IS NULL OR cache_read_micro BETWEEN 0 AND 1000000000000),
    cache_write_micro INTEGER CHECK (cache_write_micro IS NULL OR cache_write_micro BETWEEN 0 AND 1000000000000),
    PRIMARY KEY (workspace_id, version, engine, model),
    FOREIGN KEY (workspace_id, version) REFERENCES usage_price_versions (workspace_id, version) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

CREATE TRIGGER usage_price_versions_immutable BEFORE UPDATE ON usage_price_versions
BEGIN
    SELECT RAISE(ABORT, 'a price version is never edited');
END;

CREATE TRIGGER usage_prices_immutable BEFORE UPDATE ON usage_prices
BEGIN
    SELECT RAISE(ABORT, 'a price version is never edited');
END;
