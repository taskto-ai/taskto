-- The most submissions one public form link takes in 24 hours, set by a workspace admin
-- (docs/publishing.md). It was a constant of 500; that stays the default.
ALTER TABLE workspaces ADD COLUMN public_form_daily_cap INTEGER NOT NULL DEFAULT 500 CHECK (public_form_daily_cap BETWEEN 1 AND 10000);

-- The hours in which a form link has told its publisher about a submission, kept apart from the
-- inbox so that pruning the inbox never allows a second notice in the same hour. Publication ids
-- are never reused.
CREATE TABLE publication_form_notices (
    publication_id INTEGER NOT NULL REFERENCES publications (id) ON DELETE CASCADE,
    hour           TEXT NOT NULL,
    PRIMARY KEY (publication_id, hour)
) STRICT, WITHOUT ROWID;
