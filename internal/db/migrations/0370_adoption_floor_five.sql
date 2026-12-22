-- The adoption report's smallest group is now never below 5 (it was 3), and the estimate of the time
-- saved (turns times minutes an admin chose) is gone from the report, its export and its settings.
-- A workspace that asked for 3 or 4 now has 5; the minutes per turn are dropped. A row whose content
-- this changes has its version raised by one, as an admin's change would, so a form read before the
-- upgrade is refused as stale. SQLite cannot change a CHECK, so the table is rebuilt with every row
-- kept. The row still goes with its workspace and holds no person.
CREATE TABLE adoption_settings_new (
    workspace_id INTEGER PRIMARY KEY REFERENCES workspaces (id) ON DELETE CASCADE,
    min_group_size INTEGER NOT NULL DEFAULT 5 CHECK (min_group_size BETWEEN 5 AND 1000),
    version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1)
) STRICT;

INSERT INTO adoption_settings_new (workspace_id, min_group_size, version)
    SELECT workspace_id,
           MAX(min_group_size, 5),
           version + (min_group_size < 5 OR minutes_per_turn IS NOT NULL)
    FROM adoption_settings;
DROP TABLE adoption_settings;
ALTER TABLE adoption_settings_new RENAME TO adoption_settings;
