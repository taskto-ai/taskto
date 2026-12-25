-- The message a mailbox's polls can't get past (internal/integrations, mailbox_notice.go;
-- docs/integrations.md, "Refusals and limits"): the first one waiting, when a poll can't read it and
-- so reads nothing. The workspace's admins are told at the third poll in a row. The row goes with the
-- next poll that saves its position, and with the integration.
CREATE TABLE integration_mailbox_stalls (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    integration_id INTEGER NOT NULL UNIQUE REFERENCES integrations(id) ON DELETE CASCADE,
    revision INTEGER NOT NULL,
    uidvalidity INTEGER NOT NULL,
    uid INTEGER NOT NULL,
    polls INTEGER NOT NULL
) STRICT;
