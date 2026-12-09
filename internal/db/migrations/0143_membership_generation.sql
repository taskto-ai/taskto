CREATE TABLE membership_generation_counter (id INTEGER PRIMARY KEY CHECK (id = 1), value INTEGER NOT NULL) STRICT;
INSERT INTO membership_generation_counter VALUES (1, 0);
ALTER TABLE memberships ADD COLUMN generation INTEGER NOT NULL DEFAULT 0;
UPDATE memberships SET generation = rowid;
UPDATE membership_generation_counter SET value = COALESCE((SELECT max(generation) FROM memberships), 0);
CREATE TRIGGER membership_generation AFTER INSERT ON memberships BEGIN
  UPDATE membership_generation_counter SET value = value + 1 WHERE id = 1;
  UPDATE memberships SET generation = (SELECT value FROM membership_generation_counter WHERE id = 1) WHERE rowid = NEW.rowid;
END;
CREATE TRIGGER membership_identity_fixed BEFORE UPDATE OF workspace_id, user_id ON memberships
WHEN NEW.workspace_id != OLD.workspace_id OR NEW.user_id != OLD.user_id BEGIN
  SELECT RAISE(ABORT, 'membership identity cannot change');
END;
