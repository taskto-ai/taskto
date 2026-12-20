-- What a provider invoiced a workspace for one UTC month and engine, an admin's own figure
-- entered by hand and compared with the estimate; it never feeds a spending cap. The amount is
-- in millionths of the currency's major unit, the currency the price table had when it was
-- entered. A workspace keeps a bounded number of them.
CREATE TABLE usage_invoices (
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    month TEXT NOT NULL CHECK (length(month) = 7 AND month GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]' AND substr(month, 6, 2) BETWEEN '01' AND '12'),
    engine TEXT NOT NULL CHECK (length(engine) BETWEEN 1 AND 64),
    currency TEXT NOT NULL CHECK (length(currency) = 3),
    amount_micro INTEGER NOT NULL CHECK (amount_micro BETWEEN 0 AND 1000000000000),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (workspace_id, month, engine)
) STRICT, WITHOUT ROWID;

CREATE TRIGGER usage_invoices_bounded BEFORE INSERT ON usage_invoices
WHEN (SELECT count(*) FROM usage_invoices WHERE workspace_id = NEW.workspace_id) >= 1000
BEGIN
    SELECT RAISE(ABORT, 'a workspace keeps at most 1000 invoices');
END;
