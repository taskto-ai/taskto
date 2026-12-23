package conversations

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/toolapproval"
)

const (
	DefaultWaitingPrompts = 10
	MaxWaitingPrompts     = 20
	waitingPromptsWait    = 10 * time.Second
	oldestWaitingPrompt   = 24 * time.Hour
)

type WaitingPrompt struct {
	Conversation int64      `json:"conversation_id,omitempty"`
	Request      int64      `json:"request_id,omitempty"`
	Kind         string     `json:"kind"`
	Class        string     `json:"class,omitempty"`
	AskedAt      time.Time  `json:"asked_at"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
}

type WaitingPrompts struct {
	Prompts    []WaitingPrompt `json:"prompts"`
	Incomplete bool            `json:"incomplete"`
}

func plausibleAskedAt(asked, now time.Time) time.Time {
	if asked.After(now) {
		return now.UTC()
	}
	if oldest := now.Add(-oldestWaitingPrompt); asked.Before(oldest) {
		return oldest.UTC()
	}
	return asked.UTC()
}

func waitingPrompt(conversation int64, q cliworker.PermissionRequest) WaitingPrompt {
	out := WaitingPrompt{Conversation: conversation, Kind: "cli", AskedAt: plausibleAskedAt(q.AskedAt, time.Now()), ExpiresAt: q.ExpiresAt}
	switch {
	case toolapproval.IsID(q.ID):
		out.Kind, out.Class = "tool", q.Class
	case toolapproval.IsComputerID(q.ID):
		out.Kind = "computer"
	}
	return out
}

func (s *Service) AssistantWaitingPrompts(ctx context.Context, a auth.AssistantClient, limit int) (WaitingPrompts, error) {
	if limit < 1 || limit > MaxWaitingPrompts {
		return WaitingPrompts{}, ErrAssistantRequest
	}
	if err := a.Check(ctx, nil); err != nil {
		return WaitingPrompts{}, err
	}
	out := WaitingPrompts{Prompts: []WaitingPrompt{}}
	ids, more, err := s.privateActive(ctx, a)
	if err != nil {
		return out, err
	}
	var found []WaitingPrompt
	complete := true
	if s.questions != nil {
		found, complete = s.promptsOf(ctx, a.User, ids)
	}
	if ctx.Err() != nil {
		return WaitingPrompts{}, ctx.Err()
	}
	still, moreNow, err := s.privateActive(ctx, a)
	if err != nil {
		return WaitingPrompts{}, err
	}
	for _, p := range found {
		if slices.Contains(still, p.Conversation) {
			out.Prompts = append(out.Prompts, p)
		}
	}
	own, err := s.waitsOfAssistant(ctx, a)
	if err != nil {
		return WaitingPrompts{}, err
	}
	out.Prompts = append(out.Prompts, own...)
	slices.SortStableFunc(out.Prompts, func(x, y WaitingPrompt) int {
		return cmp.Or(x.AskedAt.Compare(y.AskedAt), cmp.Compare(x.Conversation, y.Conversation), cmp.Compare(x.Request, y.Request))
	})
	out.Incomplete = more || moreNow || !complete || len(out.Prompts) > limit
	out.Prompts = out.Prompts[:min(len(out.Prompts), limit)]
	return out, nil
}

func waitsOfAssistantSQL() string {
	return `SELECT 'question',conversation_id,0,asked_at,NULL FROM assistant_starts
 WHERE token_id=?1 AND ?2 AND question IS NOT NULL AND state='started'` + assistantControls + `
 UNION ALL SELECT 'request',0,r.id,strftime('%Y-%m-%dT%H:%M:%fZ',r.expires_at,'-1 day'),r.expires_at FROM assistant_starts r
 JOIN access_tokens t ON t.id=r.token_id AND t.scope_revision=r.revision
 WHERE r.token_id=?1 AND r.revision=?3 AND r.state='pending' AND r.expires_at>strftime('%Y-%m-%dT%H:%M:%fZ','now') AND ` + notifications.AssistantRequestSQL(`t`, `r`)
}

func (s *Service) waitsOfAssistant(ctx context.Context, a auth.AssistantClient) ([]WaitingPrompt, error) {
	g := a.Token.Assistant
	rows, err := s.db.QueryContext(ctx, waitsOfAssistantSQL(), a.Token.ID, g != nil && g.Questions, a.Token.ScopeRevision)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []WaitingPrompt
	for rows.Next() {
		var p WaitingPrompt
		var asked string
		var expires *string
		if err := rows.Scan(&p.Kind, &p.Conversation, &p.Request, &asked, &expires); err != nil {
			return nil, err
		}
		if p.AskedAt, err = time.Parse(time.RFC3339, asked); err != nil {
			return nil, err
		}
		if expires != nil {
			at, err := time.Parse(time.RFC3339, *expires)
			if err != nil {
				return nil, err
			}
			p.ExpiresAt = &at
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) privateActive(ctx context.Context, a auth.AssistantClient) ([]int64, bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id `+reachFrom+`
		WHERE `+reachWhere+` AND c.owner_id = ?1 AND c.archived_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id)
		ORDER BY c.updated_at DESC, c.id DESC LIMIT ?3`, a.User, a.Token.WorkspaceID, listLiveRows+1)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, false, err
		}
		ids = append(ids, id)
	}
	return ids[:min(len(ids), listLiveRows)], len(ids) > listLiveRows, rows.Err()
}

func (s *Service) promptsOf(ctx context.Context, user int64, ids []int64) ([]WaitingPrompt, bool) {
	ctx, cancel := context.WithTimeout(ctx, waitingPromptsWait)
	defer cancel()
	var mu sync.Mutex
	var out []WaitingPrompt
	complete := true
	next := make(chan int64)
	var workers sync.WaitGroup
	for range min(listLiveWorkers, len(ids)) {
		workers.Go(func() {
			for id := range next {
				asked, whole, err := s.questions.QuestionsRead(ctx, user, id)
				mu.Lock()
				complete = complete && whole && err == nil
				for _, q := range asked {
					out = append(out, waitingPrompt(id, q))
				}
				mu.Unlock()
			}
		})
	}
	for _, id := range ids {
		next <- id
	}
	close(next)
	workers.Wait()
	return out, complete
}
