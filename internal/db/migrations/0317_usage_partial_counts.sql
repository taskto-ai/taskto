-- A daily usage row adds up many turns. A count that only some of those turns reported has a
-- sum that is a lower bound, never the total, so each count keeps whether any turn left it out
-- (1) and a cost estimate can tell a partly reported day from a fully reported one. Rows from
-- before this column keep 0: their NULL counts were already unknown as a whole.
ALTER TABLE agent_usage_daily ADD COLUMN input_partial INTEGER NOT NULL DEFAULT 0 CHECK (input_partial IN (0, 1));
ALTER TABLE agent_usage_daily ADD COLUMN output_partial INTEGER NOT NULL DEFAULT 0 CHECK (output_partial IN (0, 1));
ALTER TABLE agent_usage_daily ADD COLUMN cache_read_partial INTEGER NOT NULL DEFAULT 0 CHECK (cache_read_partial IN (0, 1));
ALTER TABLE agent_usage_daily ADD COLUMN cache_write_partial INTEGER NOT NULL DEFAULT 0 CHECK (cache_write_partial IN (0, 1));
