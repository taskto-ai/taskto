-- The most submissions one public form link takes in 24 hours, set by a workspace admin
-- (docs/publishing.md). It was a constant of 500; that stays the default.
ALTER TABLE workspaces ADD COLUMN public_form_daily_cap INTEGER NOT NULL DEFAULT 500 CHECK (public_form_daily_cap BETWEEN 1 AND 10000);
