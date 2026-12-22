-- The removals log (internal/removals, docs/install.md#the-removals-log): each time access is
-- taken away, a row here, written by a trigger in the same transaction as the change, so that no
-- path (an admin's, SCIM's, the directory sync's, a person leaving, an account's purge, a cascade)
-- can leave one out. The server's commit hook (internal/db, OpenServer) copies the rows into the
-- log, a file outside the data directory, and makes it durable before the transaction commits,
-- then deletes them in that same transaction, so a committed database normally has none.
--
-- Two kinds are reversals, not removals: an account enabled again and a deletion cancelled. They
-- grant nothing when replayed; they only keep a replay from making the disable or the deletion
-- request before them again.
--
-- A row holds ids, a kind from a closed list and a time: never a name, an address or a token.
-- `target` is the shared space of a space membership; `generation` is the generation of the
-- membership (member_removed) or of the space (space_member_removed), so a replay never touches a
-- later membership or space that has the same ids. The id is the record's sequence number in the
-- log: AUTOINCREMENT keeps the highest one given in sqlite_sequence, which a backup's database
-- carries, so a restore replays exactly the records after it.
CREATE TABLE removals_outbox (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    kind         TEXT NOT NULL CHECK (kind IN (
                     'member_removed', 'account_disabled', 'account_deletion_requested',
                     'account_purged', 'space_member_removed',
                     'account_enabled', 'account_deletion_cancelled')),
    workspace_id INTEGER,
    user_id      INTEGER NOT NULL,
    target       INTEGER,
    generation   INTEGER,
    at           TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) STRICT;

CREATE TRIGGER removals_member_removed AFTER DELETE ON memberships BEGIN
  INSERT INTO removals_outbox (kind, workspace_id, user_id, generation)
  VALUES ('member_removed', OLD.workspace_id, OLD.user_id, OLD.generation);
END;

CREATE TRIGGER removals_account_disabled AFTER UPDATE OF disabled_at ON users
WHEN OLD.disabled_at IS NULL AND NEW.disabled_at IS NOT NULL BEGIN
  INSERT INTO removals_outbox (kind, user_id) VALUES ('account_disabled', NEW.id);
END;

CREATE TRIGGER removals_account_deletion_requested AFTER INSERT ON account_deletions BEGIN
  INSERT INTO removals_outbox (kind, user_id) VALUES ('account_deletion_requested', NEW.user_id);
END;

CREATE TRIGGER removals_account_purged AFTER DELETE ON users BEGIN
  INSERT INTO removals_outbox (kind, user_id) VALUES ('account_purged', OLD.id);
END;

CREATE TRIGGER removals_space_member_removed AFTER DELETE ON space_members
WHEN EXISTS (SELECT 1 FROM spaces WHERE id = OLD.space_id) BEGIN
  INSERT INTO removals_outbox (kind, workspace_id, user_id, target, generation)
  SELECT 'space_member_removed', workspace_id, OLD.user_id, id, generation FROM spaces WHERE id = OLD.space_id;
END;

CREATE TRIGGER removals_account_enabled AFTER UPDATE OF disabled_at ON users
WHEN OLD.disabled_at IS NOT NULL AND NEW.disabled_at IS NULL BEGIN
  INSERT INTO removals_outbox (kind, user_id) VALUES ('account_enabled', NEW.id);
END;

CREATE TRIGGER removals_account_deletion_cancelled AFTER DELETE ON account_deletions
WHEN OLD.purge_started_at IS NULL AND EXISTS (SELECT 1 FROM users WHERE id = OLD.user_id) BEGIN
  INSERT INTO removals_outbox (kind, user_id) VALUES ('account_deletion_cancelled', OLD.user_id);
END;
