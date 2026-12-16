ALTER TABLE publications ADD COLUMN automatic INTEGER NOT NULL DEFAULT 0 CHECK (automatic IN (0,1) AND (automatic = 0 OR kind = 'document'));
ALTER TABLE publications ADD COLUMN indexable INTEGER NOT NULL DEFAULT 0 CHECK (indexable IN (0,1) AND (indexable = 0 OR access = 'public'));
ALTER TABLE publications ADD COLUMN member_access INTEGER NOT NULL DEFAULT 0 CHECK (member_access IN (0,1) AND (member_access = 0 OR access = 'password'));
ALTER TABLE publications ADD COLUMN revision INTEGER NOT NULL DEFAULT 0;
CREATE INDEX publications_automatic ON publications(id) WHERE automatic = 1 AND revoked_at IS NULL;

CREATE TABLE publication_domains (
    publication_id INTEGER PRIMARY KEY REFERENCES publications(id) ON DELETE CASCADE,
    host TEXT NOT NULL UNIQUE,
    verified_until INTEGER NOT NULL
) STRICT;

CREATE TRIGGER clear_publication_domain AFTER UPDATE OF access, revoked_at ON publications
WHEN NEW.access <> 'public' OR NEW.revoked_at IS NOT NULL
BEGIN
    DELETE FROM publication_domains WHERE publication_id = NEW.id;
END;
