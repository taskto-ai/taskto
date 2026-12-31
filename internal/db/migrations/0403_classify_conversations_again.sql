-- Text from an owner-only conversation reached other conversations before the mark went
-- along with it: through a link, a search of the owner's conversations, or between a
-- parent and a child. Those conversations carry no mark, and what they received is only in
-- the agent runtime's history. So every unmarked conversation is classified once more, by
-- the background scan of migration 0315, which now also looks at where the text came
-- from. Until that scan is done a conversation counts as owner-only, as it did then:
-- it can't gain members, its public link isn't served, and people who read it already see
-- no replies. Marked conversations keep their mark and what their readers see.
UPDATE conversations SET owner_only_scan = 1 WHERE owner_only_content = 0 AND owner_only_scan = 0;
