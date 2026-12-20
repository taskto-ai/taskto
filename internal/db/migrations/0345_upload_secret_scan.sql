ALTER TABLE workspaces ADD COLUMN upload_secret_scan TEXT NOT NULL DEFAULT 'off' CHECK (upload_secret_scan IN ('off', 'warn', 'block'));
