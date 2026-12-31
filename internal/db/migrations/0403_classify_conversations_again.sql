-- Text from an owner-only conversation reached other conversations before the mark went
-- along with it: through a link, a search of the owner's conversations, or between a
-- parent and a child. Those conversations carry no mark, and what they received is only in
-- the agent runtime's history. So every unmarked conversation is classified once more, by
-- the background scan of migration 0315, which now also looks at where the text came
-- from. Until that scan is done a conversation counts as owner-only, as it did then:
-- it can't gain members, its public link isn't served, and people who read it already see
-- no replies. Marked conversations keep their mark and what their readers see.
--
-- unchecked_copy = 1: the conversation existed before migration 0315 and still waits for the
-- scan of then. If it is a guest's copy, nothing checked its source when it was made, so the
-- copied text counts as owner-only. A copy made since then was checked, and is judged by its
-- other entries.
--
-- A conversation bound to a skill folder can't be shared. From now on it has the mark from the
-- moment it is bound, so that its text is followed too.
ALTER TABLE conversations ADD COLUMN unchecked_copy INTEGER NOT NULL DEFAULT 0 CHECK (unchecked_copy IN (0, 1));
UPDATE conversations SET unchecked_copy = 1 WHERE owner_only_scan = 1;
UPDATE conversations SET owner_only_content = 1 WHERE id IN (SELECT conversation_id FROM skill_folders);
UPDATE conversations SET owner_only_scan = 1 WHERE owner_only_content = 0 AND owner_only_scan = 0;
