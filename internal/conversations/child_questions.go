package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentrt"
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

const codingRoundRuns = `b.provider LIKE 'cli-%' AND b.state = 'running' AND b.waiting = 0`

const ownersChildQuestion = managedChild + ` AND b.waiting = 1 AND b.question <> '' AND b.state = 'running'
	AND EXISTS (SELECT 1 FROM conversation_delegations d WHERE d.id = b.delegation AND d.closed = 1)`

func (s *Service) asksToAct(ctx context.Context, user, conversation int64) bool {
	if s.questions == nil || conversation == 0 {
		return false
	}
	asked, err := s.questions.Questions(ctx, user, conversation)
	return err == nil && len(asked) > 0
}

func (s *Service) whichAskToAct(ctx context.Context, user int64, chats []int64) []bool {
	ctx, cancel := context.WithTimeout(ctx, childQuestionsWait)
	defer cancel()
	asks := make([]bool, len(chats))
	slots := make(chan struct{}, listLiveWorkers)
	var wg sync.WaitGroup
	for i, chat := range chats {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			asks[i] = s.asksToAct(ctx, user, chat)
		})
	}
	wg.Wait()
	return asks
}

func (s *Service) MarkPermissionWaits(ctx context.Context, p Principal, f Family) {
	var at []int
	var chats []int64
	for i, c := range f.Children {
		if c.CLI != "" && c.State == "running" {
			at, chats = append(at, i), append(chats, c.Conversation)
		}
	}
	for i, asks := range s.whichAskToAct(ctx, p.User, chats) {
		if asks {
			f.Children[at[i]].State = childAsksToAct
		}
	}
}

func delegationsOf(found agentrt.Runs, run int64) []string {
	var requests []string
	for _, m := range found.Messages {
		if request, delegated := strings.CutPrefix(m.RequestID, delegateRequestPrefix); delegated && m.Run == run {
			requests = append(requests, request)
		}
	}
	return requests
}

func (s *Service) childAsks(ctx context.Context, p Principal, requests []string) (bool, error) {
	if len(requests) == 0 {
		return false, nil
	}
	asked, coding, err := s.askingChildren(ctx, p, requests)
	if err != nil || asked {
		return asked, err
	}
	return slices.Contains(s.whichAskToAct(ctx, p.User, coding), true), nil
}

func (s *Service) askingChildren(ctx context.Context, p Principal, requests []string) (asked bool, coding []int64, err error) {
	list, err := json.Marshal(requests)
	if err != nil {
		return false, nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, b.question <> '' `+managedChild+` AND b.parent_id = ?1 AND b.parent_agent = ?2 AND b.owner_id = ?3
		AND (b.question <> '' AND b.state IN ('starting', 'running') OR `+codingRoundRuns+`)
		AND b.delegation IN (SELECT id FROM conversation_delegations WHERE parent_id = ?1 AND request_id IN (SELECT value FROM json_each(?4)))`,
		p.Conversation, p.AgentConversation, p.User, string(list))
	if err != nil {
		return false, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var asks bool
		if err := rows.Scan(&id, &asks); err != nil {
			return false, nil, err
		}
		if asked = asked || asks; !asks {
			coding = append(coding, id)
		}
	}
	return asked, coding, rows.Err()
}

func (s *Service) ParentOf(ctx context.Context, q access.Querier, user, conversation int64) (int64, error) {
	var parent int64
	err := q.QueryRowContext(ctx, `SELECT b.parent_id `+managedChild+` AND `+codingRoundRuns+` AND c.id = ? AND b.owner_id = ?`, conversation, user).Scan(&parent)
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
