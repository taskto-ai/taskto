ALTER TABLE access_tokens ADD COLUMN read_conversations INTEGER NOT NULL DEFAULT 0 CHECK (read_conversations IN (0, 1));
ALTER TABLE access_tokens ADD COLUMN scope_revision TEXT NOT NULL DEFAULT '';
UPDATE access_tokens SET scope_revision = lower(hex(randomblob(16)));
