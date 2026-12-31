-- A child conversation's round on a coding agent. Its turn is a row of unattended_turns, of the kind
-- 'child' and the item '<child>:<round>'. `result` says why a child failed or was stopped: the words of
-- a turn's outcome and the reasons of an unattended turn.
ALTER TABLE conversation_children ADD COLUMN result TEXT NOT NULL DEFAULT ''
    CHECK (result IN ('', 'login_required', 'limit', 'budget', 'unavailable', 'stopped', 'approval_expired', 'effects_unknown',
        'space_lost', 'worker_outdated', 'not_allowed'));

-- Whatever stops a child owes the stop of its turn in the same transaction. The end of the owner's choice
-- of account, or a space the owner lost, says why, unless a reason was already written.
CREATE TRIGGER child_turn_stops AFTER UPDATE OF state ON conversation_children
WHEN NEW.state = 'stopping' AND OLD.state <> 'stopping' AND NEW.provider LIKE 'cli-%'
BEGIN
    UPDATE conversation_children SET result = CASE coalesce((SELECT account_ended FROM conversation_delegations WHERE id = NEW.delegation), '')
        WHEN 'login' THEN 'login_required'
        WHEN 'owner' THEN ''
        WHEN '' THEN CASE WHEN EXISTS (SELECT 1 FROM spaces s WHERE s.id = NEW.space_id AND s.generation = NEW.generation AND s.archived_at IS NULL
                AND (s.owner_id = NEW.owner_id OR EXISTS (SELECT 1 FROM space_members m WHERE m.space_id = s.id AND m.user_id = NEW.owner_id AND m.role = 'editor')))
            THEN '' ELSE 'space_lost' END
        ELSE 'not_allowed' END
    WHERE id = NEW.id AND result = '';
    UPDATE unattended_turns SET stop_reason = coalesce((SELECT nullif(result, '') FROM conversation_children WHERE id = NEW.id), 'stopped')
    WHERE kind = 'child' AND item = NEW.id || ':' || NEW.round AND state <> 'ended' AND stop_reason = '';
END;

-- The trash ends a child as the archive does: its parent's, or its own. Taking the chat back brings neither
-- the child nor the right to open more of them back.
CREATE TRIGGER children_trash AFTER UPDATE OF trashed_at ON conversations
WHEN NEW.trashed_at IS NOT NULL AND OLD.trashed_at IS NULL
BEGIN
    UPDATE conversation_delegations SET closed = 1 WHERE parent_id = NEW.id;
    UPDATE conversation_children SET state = 'stopping', prompt = ''
    WHERE (parent_id = NEW.id OR NEW.origin = 'child:' || id) AND state IN ('queued','starting','running');
END;

-- A parent that is deleted takes its children's rows with it, but their conversations stay, so the stop
-- of their turns is owed here.
CREATE TRIGGER child_turn_parent_deleted BEFORE DELETE ON conversations
BEGIN
    UPDATE unattended_turns SET stop_reason = 'not_allowed' WHERE kind = 'child' AND state <> 'ended' AND stop_reason = ''
        AND item IN (SELECT id || ':' || round FROM conversation_children WHERE parent_id = OLD.id);
END;
