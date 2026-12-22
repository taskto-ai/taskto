-- The shared spaces under a legal hold whose history an account's purge rewrote
-- (docs/audit.md, account_purged: held_spaces_rewritten).
--
-- A hold does not stop the purge from replacing the deleted person's name and address in a held
-- space's history; the purge's audit event says how many held spaces it rewrote instead. Whether a
-- hold was in force is asked when the rewrite is planned, under the space's write lock, and a row is
-- kept here for each held space, by the space's id and generation and the workspace's id and creation
-- time, so a space or a workspace that later has the same id never matches. A later try that plans
-- the rewrite again replaces or removes the row with its own answer. The rows are the purge's own
-- progress: the purge of a shared space or of a workspace leaves them, and they go with the
-- deletion's (the account's).
CREATE TABLE purge_held_rewrites (
    user_id              INTEGER NOT NULL REFERENCES account_deletions (user_id) ON DELETE CASCADE,
    space_id             INTEGER NOT NULL,
    space_generation     INTEGER NOT NULL,
    workspace_id         INTEGER NOT NULL,
    workspace_created_at TEXT NOT NULL,
    PRIMARY KEY (user_id, space_id, space_generation)
) STRICT;

-- A purge that rewrote history before this migration has no record of which spaces were held then,
-- so its event leaves held_spaces_rewritten out (not measured) instead of reporting none.
ALTER TABLE account_deletions ADD COLUMN held_rewrites_unknown INTEGER NOT NULL DEFAULT 0 CHECK (held_rewrites_unknown IN (0, 1));

UPDATE account_deletions SET held_rewrites_unknown = 1
WHERE EXISTS (SELECT 1 FROM purge_anonymized a WHERE a.user_id = account_deletions.user_id AND a.commits > 0);
