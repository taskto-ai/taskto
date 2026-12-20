-- A monthly spending cap for each person of a SCIM directory group (docs/budgets.md), in the
-- currency of the workspace's price table and in millionths of its major unit, like a person's
-- cap. Stored and edited only: admission and alerts do not read it yet. The composite key keeps a
-- row of one workspace from naming a group of another, and a deleted group or workspace takes
-- its cap with it.
CREATE UNIQUE INDEX scim_groups_by_id_workspace ON scim_groups (id, workspace_id);

CREATE TABLE usage_group_budgets (
    group_id INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    cap_micro INTEGER NOT NULL CHECK (cap_micro BETWEEN 0 AND 1000000000000),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    FOREIGN KEY (group_id, workspace_id) REFERENCES scim_groups (id, workspace_id) ON DELETE CASCADE
) STRICT;

CREATE INDEX usage_group_budgets_by_workspace ON usage_group_budgets (workspace_id);
