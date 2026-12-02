-- The subject an email arrived with, kept so a reply can answer under it ("Re: <subject>").
-- NULL for a receipt made before this column, and for every channel that has no subject.
-- It is text from the sender: it is never logged or audited, only put in the reply's subject
-- line by the mailbox's sender.
ALTER TABLE app_message_receipts ADD COLUMN subject TEXT
    CHECK (subject IS NULL OR length(CAST(subject AS BLOB)) <= 998);
