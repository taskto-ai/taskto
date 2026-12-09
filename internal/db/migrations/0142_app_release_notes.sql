ALTER TABLE app_releases ADD COLUMN note TEXT NOT NULL DEFAULT '';

CREATE TRIGGER app_releases_note_immutable
BEFORE UPDATE OF note ON app_releases
BEGIN
    SELECT RAISE(ABORT, 'a release cannot be changed');
END;
