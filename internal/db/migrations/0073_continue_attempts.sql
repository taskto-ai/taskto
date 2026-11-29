-- One row per continue the server dispatched to the agent runtime. The id goes to the
-- runtime with the request and is stored there with the submission in the transaction that
-- admits the turn, so the outcome of a request whose answer was lost is read by this id and
-- never inferred from the conversation's current state. A job on the general scheduler
-- settles rows that are still live after their admit-by time (internal/conversations).
CREATE TABLE continue_attempts (
    id              TEXT PRIMARY KEY CHECK (length(id) = 32),
    conversation_id INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    after_entry     INTEGER NOT NULL,
    expect_revision INTEGER NOT NULL,
    provider        TEXT NOT NULL,
    model_id        TEXT NOT NULL,
    -- Unix milliseconds. Nothing is admitted by the runtime after admit_by.
    admit_by        INTEGER NOT NULL,
    state           TEXT NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'admitted', 'settled', 'refused', 'lost')),
    submission_id   INTEGER,
    created_at      INTEGER NOT NULL,
    ended_at        INTEGER,
    CHECK (state NOT IN ('admitted', 'settled') OR submission_id IS NOT NULL),
    CHECK ((state IN ('settled', 'refused', 'lost')) = (ended_at IS NOT NULL))
) STRICT;

CREATE INDEX continue_attempts_by_conversation ON continue_attempts (conversation_id);
CREATE INDEX continue_attempts_by_age ON continue_attempts (created_at);
CREATE INDEX continue_attempts_by_end ON continue_attempts (ended_at);
