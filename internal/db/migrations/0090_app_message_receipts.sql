-- A record an integration created from an inbound message (internal/apps).
-- created_system names the integration that received it, the same '<kind>:<id>' as
-- updated_system, so a record with no user can still say who brought it in.
ALTER TABLE app_rows ADD COLUMN created_system TEXT
    CHECK (created_system IS NULL OR
        (created_system GLOB 'integration:[0-9]*' AND created_system NOT GLOB 'integration:*[^0-9]*'));

-- One row per message an app kept. The provider's id is the idempotency key, so a
-- replay writes nothing new. channel and reply_to are the sender as the message
-- arrived: a later edit of the record cannot change where a reply would go.
-- Deleting the record (the retention sweep's hard delete) deletes this row with it.
CREATE TABLE app_message_receipts (
    app_id              INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    integration_id      INTEGER NOT NULL REFERENCES integrations (id) ON DELETE CASCADE,
    provider_message_id TEXT NOT NULL CHECK (length(provider_message_id) BETWEEN 1 AND 255),
    row_id              INTEGER NOT NULL REFERENCES app_rows (id) ON DELETE CASCADE,
    channel             TEXT NOT NULL CHECK (channel IN ('email', 'whatsapp', 'instagram')),
    reply_to            TEXT NOT NULL CHECK (length(reply_to) BETWEEN 1 AND 320),
    PRIMARY KEY (app_id, integration_id, provider_message_id)
) STRICT;

CREATE INDEX app_message_receipts_by_row ON app_message_receipts (row_id);
