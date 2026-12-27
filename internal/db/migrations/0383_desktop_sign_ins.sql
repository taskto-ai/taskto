-- The one-time code that hands a browser's sign-in to the desktop app (docs/desktop-app.md#signing-in).
-- A row is a permission the person gave in their own browser, for the program that knows the verifier
-- of the challenge. The code itself is never stored, only its MAC under the server's key.
--
-- The row belongs to the browser's session and there is one per session, so a new approval replaces
-- the last, and a session that ends (sign-out, a changed password, a disabled account) takes its code
-- with it. Who signs in, how they signed in and since when are read from that session when the code
-- is used, never copied here.
CREATE TABLE desktop_sign_ins (
    session_id INTEGER PRIMARY KEY REFERENCES sessions (id) ON DELETE CASCADE,
    code_mac   BLOB NOT NULL UNIQUE CHECK (length(code_mac) = 32),
    challenge  BLOB NOT NULL CHECK (length(challenge) = 32),
    expires_at TEXT NOT NULL
) STRICT;

CREATE INDEX desktop_sign_ins_by_expiry ON desktop_sign_ins (expires_at);
