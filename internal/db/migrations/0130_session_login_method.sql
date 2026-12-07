-- How a session signed in. 'sso' (with a binding of the provider's configuration, kept as a
-- keyed digest only) is written by the single sign-on callback and nowhere else; every
-- session made before this migration, and every password, reset, invite and second-step
-- session, is a password session with no binding. The binding is what the settings screen
-- compares with the configuration that will start next, so a person who turns passwords off
-- has proved a way back in.
ALTER TABLE sessions ADD COLUMN login_method TEXT NOT NULL DEFAULT 'password' CHECK (login_method IN ('password', 'sso'));
ALTER TABLE sessions ADD COLUMN sso_binding TEXT NOT NULL DEFAULT '';
