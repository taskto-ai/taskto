-- A workspace may require two-factor login of its members who sign in with a password. Off by
-- default, so nothing changes until an admin turns it on. A member who signs in through single
-- sign-on is never asked: the identity provider owns their second factor.
ALTER TABLE workspaces ADD COLUMN require_two_factor INTEGER NOT NULL DEFAULT 0 CHECK (require_two_factor IN (0, 1));
