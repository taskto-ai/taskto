-- An app's number is never given to another app. SQLite hands the next number as the largest one
-- in the table plus one, so after the newest app is deleted (or moved to a private space that is
-- then deleted) its number would go to the next app, and what is kept by the number would be
-- that app's: an app form's link names its app by number. The mark is raised in the transaction
-- that deletes an app, whatever deletes it, and a new app takes a number above it
-- (internal/apps, create), the way user_ids does for accounts.
CREATE TABLE app_ids (
    id   INTEGER PRIMARY KEY CHECK (id = 1),
    high INTEGER NOT NULL CHECK (high >= 0)
) STRICT;

INSERT INTO app_ids (id, high) VALUES (1, coalesce((SELECT max(id) FROM apps), 0));

CREATE TRIGGER apps_remember_id
BEFORE DELETE ON apps
BEGIN
    UPDATE app_ids SET high = max(high, OLD.id) WHERE id = 1;
END;
