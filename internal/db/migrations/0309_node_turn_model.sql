-- The model a computer's turn was dispatched with, kept so a reattached turn records the same
-- model as the dispatch did. Empty is the CLI's own default, which the runtime did not name.
ALTER TABLE node_turns ADD COLUMN model TEXT NOT NULL DEFAULT '' CHECK (length(model) <= 256);
