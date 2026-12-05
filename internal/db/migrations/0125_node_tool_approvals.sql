-- The owner's questions about a taskto tool that a CLI turn on a paired computer wants to call and
-- that changes something (docs/paired-computers.md). A row is one exact call of one execution of
-- a turn: the server asks, the owner answers, and the call runs once with the answer, decided by
-- the server alone. WITHOUT ROWID so the id is the only key a replacement could go through.
CREATE TABLE node_tool_approvals (
    id              TEXT PRIMARY KEY,
    execution       TEXT NOT NULL REFERENCES node_turns (execution) ON DELETE CASCADE,
    user_id         INTEGER NOT NULL,
    conversation_id INTEGER NOT NULL,
    tool            TEXT NOT NULL,
    args_hash       TEXT NOT NULL,
    targets         TEXT NOT NULL,
    summary         TEXT NOT NULL,
    state           TEXT NOT NULL,
    created_at      INTEGER NOT NULL,
    expires_at      INTEGER NOT NULL,
    CHECK (length(CAST(id AS BLOB)) = 35 AND length(id) = 35 AND substr(id, 1, 3) = 'na_' AND substr(id, 4) NOT GLOB '*[^0-9a-f]*'),
    CHECK (length(CAST(args_hash AS BLOB)) = 64 AND length(args_hash) = 64 AND args_hash NOT GLOB '*[^0-9a-f]*'),
    CHECK (length(CAST(tool AS BLOB)) BETWEEN 1 AND 64 AND length(tool) = length(CAST(tool AS BLOB)) AND tool NOT GLOB '*[^a-z0-9_]*'),
    CHECK (length(CAST(targets AS BLOB)) <= 256),
    CHECK (length(CAST(summary AS BLOB)) <= 2048),
    CHECK (state IN ('pending', 'allowed', 'denied', 'used', 'expired')),
    CHECK (expires_at > created_at AND expires_at <= created_at + 1200000)
) STRICT, WITHOUT ROWID;

CREATE UNIQUE INDEX node_tool_approvals_live_call ON node_tool_approvals (execution, args_hash, targets)
    WHERE state IN ('pending', 'allowed');
CREATE INDEX node_tool_approvals_by_conversation ON node_tool_approvals (user_id, conversation_id, state);
CREATE INDEX node_tool_approvals_by_expiry ON node_tool_approvals (expires_at);

-- A question is only ever made pending, for an open turn of the same person and conversation, that
-- lasts at least as long as the question, and never takes the place of another row: INSERT OR
-- REPLACE would delete the old row without its UPDATE guards seeing it.
CREATE TRIGGER node_tool_approvals_insert BEFORE INSERT ON node_tool_approvals
WHEN NEW.state IS NOT 'pending'
    OR NOT EXISTS (SELECT 1 FROM node_turn_live t WHERE t.execution = NEW.execution AND t.user_id = NEW.user_id
        AND t.conversation_id = NEW.conversation_id AND NEW.expires_at <= t.deadline_at)
    OR EXISTS (SELECT 1 FROM node_tool_approvals a WHERE a.id = NEW.id
        OR (a.execution = NEW.execution AND a.args_hash = NEW.args_hash AND a.targets = NEW.targets AND a.state IN ('pending', 'allowed')))
BEGIN
    SELECT RAISE(ABORT, 'a question is a new pending row for an open turn and takes no other row''s place');
END;

-- Only the state moves, and only forward: the owner's answer, the claim that uses an Allow once,
-- and the end of a question's time.
CREATE TRIGGER node_tool_approvals_fixed BEFORE UPDATE ON node_tool_approvals
WHEN NEW.id IS NOT OLD.id OR NEW.execution IS NOT OLD.execution OR NEW.user_id IS NOT OLD.user_id
    OR NEW.conversation_id IS NOT OLD.conversation_id OR NEW.tool IS NOT OLD.tool OR NEW.args_hash IS NOT OLD.args_hash
    OR NEW.targets IS NOT OLD.targets OR NEW.summary IS NOT OLD.summary OR NEW.created_at IS NOT OLD.created_at
    OR NEW.expires_at IS NOT OLD.expires_at
    OR NOT (NEW.state IS OLD.state
        OR (OLD.state = 'pending' AND NEW.state IN ('allowed', 'denied', 'expired'))
        OR (OLD.state = 'allowed' AND NEW.state IN ('used', 'expired')))
BEGIN
    SELECT RAISE(ABORT, 'a question''s state only moves forward and nothing else of it changes');
END;

-- Every path that ends a turn sets ended_at (migrations 0120 and 0122), so the questions of that
-- execution go in the same statement.
CREATE TRIGGER node_tool_approvals_turn_ended AFTER UPDATE OF ended_at ON node_turns
WHEN NEW.ended_at IS NOT NULL
BEGIN
    DELETE FROM node_tool_approvals WHERE execution = NEW.execution;
END;
