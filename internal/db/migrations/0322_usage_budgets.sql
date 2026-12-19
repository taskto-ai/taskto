-- A monthly spending cap per person, in the workspace's price-table currency, and the
-- reservations that keep concurrent turns from overrunning it. A cap is in millionths of the
-- currency's major unit; a row with no user is the workspace default for members with no cap
-- of their own; a person's row with no cap is an exemption from that default. A reservation
-- is the bound a turn may add, held from its admission until its usage is recorded or it
-- expires, so the next admission counts it.
CREATE TABLE usage_budgets (
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    user_id INTEGER REFERENCES users (id) ON DELETE CASCADE,
    cap_micro INTEGER CHECK (cap_micro BETWEEN 0 AND 1000000000000),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    CHECK (user_id IS NOT NULL OR cap_micro IS NOT NULL)
) STRICT;

CREATE UNIQUE INDEX usage_budgets_person ON usage_budgets (workspace_id, ifnull(user_id, 0));

CREATE TABLE usage_budget_reservations (
    id INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    amount INTEGER NOT NULL CHECK (amount >= 0),
    expires_at TEXT NOT NULL
) STRICT;

CREATE INDEX usage_budget_reservations_person ON usage_budget_reservations (workspace_id, user_id);

CREATE INDEX usage_budget_reservations_expiry ON usage_budget_reservations (expires_at);
