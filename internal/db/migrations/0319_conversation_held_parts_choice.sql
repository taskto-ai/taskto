-- held_parts_notified_at: when the owner of a shared conversation whose classification marked it
-- (reader_hold_from) was told, once, that parts are hidden from its readers and need their choice.
-- reader_parts_shown_at: when the owner chose to show those parts to the readers it has; the hold
-- no longer applies while it is set, and it is cleared when the last reader is removed, so a
-- conversation shared again is held again until chosen again.
ALTER TABLE conversations ADD COLUMN held_parts_notified_at TEXT;
ALTER TABLE conversations ADD COLUMN reader_parts_shown_at TEXT;

CREATE TRIGGER conversation_members_clear_shown_parts AFTER DELETE ON conversation_members
WHEN NOT EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = OLD.conversation_id)
BEGIN
    UPDATE conversations SET reader_parts_shown_at = NULL
    WHERE id = OLD.conversation_id AND reader_parts_shown_at IS NOT NULL;
END;
