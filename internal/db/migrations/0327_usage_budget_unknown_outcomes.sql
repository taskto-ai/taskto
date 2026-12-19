ALTER TABLE usage_budget_reservations ADD COLUMN unknown INTEGER NOT NULL DEFAULT 0 CHECK (unknown IN (0, 1));
ALTER TABLE usage_budget_reservations ADD COLUMN token TEXT NOT NULL DEFAULT '';
