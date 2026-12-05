-- A count that goes up, in the statement's own transaction, whenever a person's computers or one computer
-- loses its access: a person's account is disabled or asks to be deleted, a computer loses its last
-- workspace (the owner's change, a member's removal or the admins' switch). A connection that read these
-- counts before the loss never becomes usable after it, even when the access came back (docs/paired-computers.md).
ALTER TABLE users ADD COLUMN node_loss_epoch INTEGER NOT NULL DEFAULT 0;
ALTER TABLE nodes ADD COLUMN loss_epoch INTEGER NOT NULL DEFAULT 0;
