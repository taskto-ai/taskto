ALTER TABLE conversations ADD COLUMN completed INTEGER NOT NULL DEFAULT 0 CHECK (completed IN (0, 1));
ALTER TABLE conversations ADD COLUMN completion_version INTEGER NOT NULL DEFAULT 0;
