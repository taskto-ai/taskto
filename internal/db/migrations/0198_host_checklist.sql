CREATE TABLE host_checklist (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    step TEXT NOT NULL CHECK (step IN ('twoFactor', 'console', 'ssh', 'watch', 'backup')),
    PRIMARY KEY (user_id, step)
) STRICT;
