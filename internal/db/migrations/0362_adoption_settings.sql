-- A workspace's two settings for the adoption report, none of which holds a person: the smallest
-- group the report shows as a number (default 5, never below 3, which the report's own code also
-- enforces) and the minutes one agent turn is taken to save (unset until an admin chooses one).
-- A workspace with no row has the defaults and version 0; the first change inserts the row at
-- version 1 and each later change raises the version by one. The row goes with its workspace.
CREATE TABLE adoption_settings (
    workspace_id INTEGER PRIMARY KEY REFERENCES workspaces (id) ON DELETE CASCADE,
    min_group_size INTEGER NOT NULL DEFAULT 5 CHECK (min_group_size BETWEEN 3 AND 1000),
    minutes_per_turn INTEGER CHECK (minutes_per_turn IS NULL OR minutes_per_turn BETWEEN 1 AND 240),
    version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1)
) STRICT;
