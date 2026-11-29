-- What a message's send answered, kept by the conversation and the request's idempotency key
-- (request_id), so a retry of the same send gets the same submission and the same list of left-out
-- links as the first one, whatever the linked conversations can be read as by then.
CREATE TABLE conversation_send_results (
    conversation_id INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    request_id      TEXT NOT NULL,
    submission_id   INTEGER NOT NULL,
    skipped         TEXT NOT NULL,
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (conversation_id, request_id)
) STRICT;
