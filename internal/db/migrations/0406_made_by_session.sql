-- Which session made a desktop app's session or an access token (a connected assistant's
-- included), so that a sign-in the server ends in the agent's browser takes along what was made
-- with it (docs/agent-browser.md). It is the maker's public_id, which is never given twice,
-- unlike sessions.id. NULL: no session is known, as for everything made before this migration.
--
-- It isn't a foreign key: a session that ends in any other way (signed out, expired, revoked)
-- leaves what it made as it is. What it made then passes to the session that made it, if there
-- is one, so a link in the middle can go and the first one still finds all of it.
ALTER TABLE sessions ADD COLUMN made_by TEXT;
ALTER TABLE access_tokens ADD COLUMN made_by TEXT;

CREATE INDEX sessions_by_maker ON sessions (made_by) WHERE made_by IS NOT NULL;
CREATE INDEX access_tokens_by_maker ON access_tokens (made_by) WHERE made_by IS NOT NULL;

CREATE TRIGGER sessions_pass_on_what_they_made
AFTER DELETE ON sessions
BEGIN
    UPDATE sessions SET made_by = OLD.made_by WHERE made_by = OLD.public_id;
    UPDATE access_tokens SET made_by = OLD.made_by WHERE made_by = OLD.public_id;
END;
