ALTER TABLE routine_runs ADD COLUMN refused_class TEXT NOT NULL DEFAULT '' CHECK (refused_class IN ('', 'write', 'destructive', 'external', 'browser', 'computer'));
