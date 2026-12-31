ALTER TABLE node_turns ADD COLUMN approval_expired INTEGER NOT NULL DEFAULT 0
    CHECK (approval_expired IN (0, 1) AND (approval_expired = 0 OR ended_at IS NOT NULL));

CREATE TRIGGER node_turns_keep_approval_expiry
BEFORE UPDATE OF approval_expired ON node_turns
WHEN OLD.ended_at IS NOT NULL AND NEW.approval_expired <> OLD.approval_expired
BEGIN
    SELECT RAISE(ABORT, 'an ended turn keeps its approval outcome');
END;
