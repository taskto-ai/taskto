-- Which of the shared spaces whose history an account's purge rewrote were under a legal hold
-- (docs/audit.md, account_purged: held_spaces_rewritten).
--
-- A hold does not stop the purge from replacing the deleted person's name and address in a held
-- space's history; the purge's audit event says how many held spaces it rewrote instead. Whether a
-- hold was in force is asked when the rewrite is planned, under the space's write lock, and kept with
-- the space's count in the same row: the space's workspace when a hold was in force, NULL otherwise.
-- A later try that plans the rewrite again replaces it, like the count. The rows go with the
-- deletion's (the account's).
ALTER TABLE purge_anonymized ADD COLUMN held_workspace_id INTEGER CHECK (held_workspace_id IS NULL OR held_workspace_id > 0);
