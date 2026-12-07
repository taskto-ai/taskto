-- How hard a model that reasons thinks in this conversation: "low", "medium" or "high", chosen
-- by the owner. NULL, the default, leaves it to the engine. It is read when each turn starts;
-- it is not a permission and changes nothing a CLI may run.
ALTER TABLE conversations ADD COLUMN effort TEXT
    CHECK (effort IS NULL OR effort IN ('low', 'medium', 'high'));
