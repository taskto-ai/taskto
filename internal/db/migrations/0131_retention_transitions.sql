-- A shorter retention is saved together with the moment it was confirmed. The first cleanup
-- under it cuts off at that moment minus the new retention, so rows that age past the cutoff
-- afterwards are not part of what the operator was shown. The cleanup that ran to its end
-- deletes the row, a restart before that resumes with the same bound, and a newer saving
-- replaces it with a higher revision.
CREATE TABLE retention_transitions (
    setting  TEXT PRIMARY KEY CHECK (setting IN ('audit_retention', 'app_deleted_retention')),
    as_of    TEXT NOT NULL,
    revision INTEGER NOT NULL CHECK (revision >= 1)
) STRICT;
