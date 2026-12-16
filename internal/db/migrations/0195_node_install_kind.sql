-- Which install a paired computer has: a node that runs as the person (user) or the protected install with its own gate account (protected). Every computer paired before this column is protected.
ALTER TABLE nodes ADD COLUMN install TEXT NOT NULL DEFAULT 'protected' CHECK (install IN ('user', 'protected'));
