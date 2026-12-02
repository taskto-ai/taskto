ALTER TABLE integration_sends ADD COLUMN completed INTEGER NOT NULL DEFAULT 0 CHECK (completed IN (0, 1));
ALTER TABLE integration_sends ADD COLUMN completed_field TEXT CHECK (completed_field IS NULL OR (completed = 1 AND state = 'sent' AND completed_field <> ''));
