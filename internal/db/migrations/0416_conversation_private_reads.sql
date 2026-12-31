-- What the server knows of the owner's private space in a conversation, for the owner's share
-- dialog only; it never stops a share:
-- 0: nothing of the owner's private space was given to the agent here.
-- 1: it may have been. A coding agent had a copy of the space's files, or the conversation is from
--    before this migration, when nothing recorded it.
-- 2: a tool returned text of it, or an app of that space started the conversation.
-- The default is 1, so every older conversation has it with no row rewritten, and so does one made by
-- code that doesn't say otherwise; the server creates a conversation with 0.
-- The value only goes up, and follows the text into another conversation of the same owner.
ALTER TABLE conversations ADD COLUMN private_reads INTEGER NOT NULL DEFAULT 1 CHECK (private_reads IN (0, 1, 2));
