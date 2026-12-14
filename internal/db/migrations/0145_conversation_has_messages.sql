-- Whether anything was ever said in a conversation. The list shows a person's own
-- conversation only once it has a message or a title, so the empty ones that the
-- microphone or the attach button create and a reload leaves behind do not pile up.
-- Nothing is deleted: an empty conversation is still reachable by its link.
ALTER TABLE conversations ADD COLUMN has_messages INTEGER NOT NULL DEFAULT 0 CHECK (has_messages IN (0, 1));

UPDATE conversations SET has_messages = 1
WHERE updated_at <> created_at OR title <> '' OR origin IS NOT NULL
   OR EXISTS (SELECT 1 FROM conversation_members m WHERE m.conversation_id = conversations.id);
