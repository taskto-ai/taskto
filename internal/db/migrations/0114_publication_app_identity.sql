-- An app form's link remembers when its app was created. App numbers are reused by SQLite
-- after the largest one is deleted, so the number alone can't tell a link's app from a later one.
ALTER TABLE publications ADD COLUMN subject_created_at TEXT;
