package conversations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/notifications"
)

const (
	childAsksOwner     = "needs_you"
	childAsksToAct     = "needs_permission"
	childQuestionsWait = 3 * time.Second
)

const managedChild = `FROM conversation_children b
	JOIN conversations c ON c.origin = 'child:' || b.id AND c.origin_kind = 'child' AND c.owner_id = b.owner_id AND c.workspace_id = b.workspace_id
	JOIN conversations p ON p.id = b.parent_id AND p.agent_id = b.parent_agent AND p.owner_id = b.owner_id
	WHERE b.disposition <> 'adopted' AND p.archived_at IS NULL AND p.trashed_at IS NULL AND c.archived_at IS NULL AND c.trashed_at IS NULL
	AND NOT EXISTS (SELECT 1 FROM conversation_members m WHERE m.conversation_id IN (p.id, c.id))`

const ownersChildQuestion = managedChild + ` AND b.waiting = 1 AND b.question <> '' AND b.state = 'running'
	AND EXISTS (SELECT 1 FROM conversation_delegations d WHERE d.id = b.delegation AND d.closed = 1)`

func (s *Service) asksToAct(ctx context.Context, user, conversation int64) bool {
	if s.questions == nil || conversation == 0 {
		return false
	}
	asked, err := s.questions.Questions(ctx, user, conversation)
	return err == nil && len(asked) > 0
}

func (s *Service) MarkPermissionWaits(ctx context.Context, p Principal, f Family) {
	ctx, cancel := context.WithTimeout(ctx, childQuestionsWait)
	defer cancel()
	for i, c := range f.Children {
		if c.CLI != "" && c.State == "running" && s.asksToAct(ctx, p.User, c.Conversation) {
			f.Children[i].State = childAsksToAct
		}
	}
}

func (s *Service) childAsks(ctx context.Context, p Principal) (bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, b.waiting `+managedChild+` AND b.parent_id = ? AND b.parent_agent = ? AND b.owner_id = ? AND b.state = 'running'
		AND (b.waiting = 1 OR b.provider LIKE 'cli-%')`, p.Conversation, p.AgentConversation, p.User)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var running []int64
	for rows.Next() {
		var id int64
		var waiting bool
		if err := rows.Scan(&id, &waiting); err != nil {
			return false, err
		}
		if waiting {
			return true, nil
		}
		running = append(running, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, childQuestionsWait)
	defer cancel()
	return slices.ContainsFunc(running, func(id int64) bool { return s.asksToAct(ctx, p.User, id) }), nil
}

func (s *Service) ParentOf(ctx context.Context, q access.Querier, user, conversation int64) (int64, error) {
	var parent int64
	err := q.QueryRowContext(ctx, `SELECT b.parent_id `+managedChild+` AND c.id = ? AND b.owner_id = ?`, conversation, user).Scan(&parent)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return parent, err
}

func (s *Service) ChildQuestions(ctx context.Context) ([]notifications.Notice, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT b.id, b.round, b.owner_id, b.workspace_id, b.parent_id, b.parent_agent `+ownersChildQuestion)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []notifications.Notice
	for rows.Next() {
		n := notifications.Notice{Kind: notifications.KindQuestion}
		if err := rows.Scan(&n.Ref.Child, &n.Ref.Run, &n.UserID, &n.WorkspaceID, &n.Ref.Conversation, &n.Ref.ConversationRuntime); err != nil {
			return nil, err
		}
		n.DedupeKey = fmt.Sprintf("child:%d:%d", n.Ref.Child, n.Ref.Run)
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Service) ChildQuestionWaits(ctx context.Context, q access.Querier, user int64, ref notifications.Ref) (bool, error) {
	var waits bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 `+ownersChildQuestion+` AND b.id = ? AND b.round = ? AND b.owner_id = ? AND b.parent_id = ? AND b.parent_agent = ?)`,
		ref.Child, ref.Run, user, ref.Conversation, ref.ConversationRuntime).Scan(&waits)
	return waits, err
}
