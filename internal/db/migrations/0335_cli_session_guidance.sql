ALTER TABLE cli_sessions ADD COLUMN guidance_confirmed INTEGER NOT NULL DEFAULT 0 CHECK (guidance_confirmed IN (0, 1));
