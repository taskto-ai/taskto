-- A coding agent turn that started without its owner stays open until the CLI worker confirms its end
-- (0404). When the worker is gone for good nobody can, so the server's operator may declare its turns
-- gone. gone marks such a turn: it ended as work that may have run (launches above zero), it is never
-- shown or followed again, and like every ended row it can't be changed. It has no names or content.
ALTER TABLE unattended_turns ADD COLUMN gone INTEGER NOT NULL DEFAULT 0
    CHECK (gone = 0 OR (gone = 1 AND state = 'ended' AND launches > 0));

-- The stop that is still owed to a worker that comes back after its turns were declared gone: the
-- process must end there, not go on. It is apart from the ledger so that it holds back no purge and
-- outlives the conversation, the account and the workspace (no foreign keys, like the ledger). A row
-- goes when a worker confirms that the turn is over. identity is the worker's name for the owner.
CREATE TABLE unattended_gone_stops (
    turn TEXT PRIMARY KEY CHECK (length(turn) BETWEEN 1 AND 80),
    user_id INTEGER NOT NULL,
    identity TEXT NOT NULL DEFAULT '',
    declared_at INTEGER NOT NULL,
    tried_at INTEGER NOT NULL DEFAULT 0
) STRICT, WITHOUT ROWID;

CREATE INDEX unattended_gone_stops_tried ON unattended_gone_stops(tried_at, turn);

-- purge_blocked gets one more closed reason, cli_worker_away: the purge waits for such turns while the
-- coding agents are off or their worker doesn't answer. The list is a CHECK of the column, so the
-- column is made again with the values it had.
ALTER TABLE workspace_deletions ADD COLUMN purge_blocked_now TEXT CHECK (purge_blocked_now IS NULL OR purge_blocked_now IN
    ('legal_hold', 'no_backup_schedule', 'backup_pending', 'backup_unreadable', 'files_not_removed', 'cleanups_pending', 'cli_worker_away', 'setup_workspace', 'purge_failed'));
UPDATE workspace_deletions SET purge_blocked_now = purge_blocked WHERE purge_blocked IS NOT NULL;
ALTER TABLE workspace_deletions DROP COLUMN purge_blocked;
ALTER TABLE workspace_deletions RENAME COLUMN purge_blocked_now TO purge_blocked;
