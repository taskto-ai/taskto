-- What a sign-in the server found in the agent's browser had done, for the person to read once
-- (docs/agent-browser.md).
--
-- audit_events.session is the public_id of the login an event was made with, or of the login that
-- made the access token it was made with. It is never given twice, no route returns it, and it is
-- NULL for every event from before this migration, for one with no login (a background job), and
-- for the use of a token. A login that ends stays named, by an id that then leads nowhere.
ALTER TABLE audit_events ADD COLUMN session TEXT;
CREATE INDEX audit_events_by_session ON audit_events (session, id) WHERE session IS NOT NULL;

-- One row per login found and ended: when it was made, what it said of its browser, and how much
-- ended with it. It holds nothing of what was done: that is read from the audit log each time.
CREATE TABLE found_sign_ins (
    id                   INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id              INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    browser              TEXT NOT NULL,
    os                   TEXT NOT NULL,
    started_at           TEXT NOT NULL,
    ended_at             TEXT NOT NULL,
    desktop_logins_ended INTEGER NOT NULL,
    access_ended         INTEGER NOT NULL
) STRICT;
CREATE INDEX found_sign_ins_by_user ON found_sign_ins (user_id, id DESC);
CREATE INDEX found_sign_ins_by_end ON found_sign_ins (ended_at);

-- The logins of a report: the one found and the desktop logins that ended with it.
CREATE TABLE found_sign_in_sessions (
    session  TEXT PRIMARY KEY,
    found_id INTEGER NOT NULL REFERENCES found_sign_ins (id) ON DELETE CASCADE
) STRICT;
CREATE INDEX found_sign_in_sessions_by_report ON found_sign_in_sessions (found_id);

-- A desktop login that ends in any other way hands what it did to the login that made it, as
-- migration 0406 does with what it made. One in a report keeps its own.
CREATE TRIGGER sessions_pass_on_what_they_did
AFTER DELETE ON sessions
WHEN OLD.made_by IS NOT NULL AND NOT EXISTS (SELECT 1 FROM found_sign_in_sessions WHERE session = OLD.public_id)
BEGIN
    UPDATE audit_events SET session = OLD.made_by WHERE session = OLD.public_id;
END;
