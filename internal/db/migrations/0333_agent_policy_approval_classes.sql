-- The tool classes whose calls the workspace's admins make subject to the conversation owner's
-- approval. Like denied_classes it holds class names, narrows only and defaults to none; the
-- class read is never in it, since a read changes and sends nothing.
ALTER TABLE agent_policies ADD COLUMN approval_classes TEXT NOT NULL DEFAULT '[]'
    CHECK (json_valid(approval_classes) AND json_type(approval_classes) = 'array' AND length(approval_classes) <= 256);
