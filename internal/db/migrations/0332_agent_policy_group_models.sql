-- A directory group's own model allow-list in the workspace agent policy (docs/agent-policy.md). A
-- group's list can only narrow the workspace's allowed_models: a person's effective list is the
-- workspace list clipped by the union of the non-empty lists of their groups. A group with no row
-- says nothing, and a row is never empty: saving an empty list removes it.
--
-- workspace_id is kept beside group_id and must be the group's own workspace, so a list never
-- applies in another workspace than the group's. The group's rows are bounded by scim_groups
-- (scimgroups.MaxGroups per workspace), so this table is too.
--
-- models is a JSON array of at most 200 names, checked like agent_policies.allowed_models:
-- length() counts characters and a name of 256 UTF-16 code units is at most 256 * 6 characters
-- in JSON, so the longest value is 200 * (256 * 6 + 3) + 1 = 307801 characters.
CREATE UNIQUE INDEX scim_groups_by_id_and_workspace ON scim_groups (id, workspace_id);

CREATE TABLE agent_policy_group_models (
    group_id     INTEGER PRIMARY KEY,
    workspace_id INTEGER NOT NULL,
    models       TEXT NOT NULL CHECK (json_valid(models) AND json_type(models) = 'array' AND json_array_length(models) BETWEEN 1 AND 200 AND length(models) <= 307801),
    updated_by   INTEGER REFERENCES users (id) ON DELETE SET NULL,
    updated_at   TEXT NOT NULL CHECK (length(updated_at) = 24),
    FOREIGN KEY (group_id, workspace_id) REFERENCES scim_groups (id, workspace_id) ON DELETE CASCADE
) STRICT;

CREATE INDEX agent_policy_group_models_by_workspace ON agent_policy_group_models (workspace_id);
