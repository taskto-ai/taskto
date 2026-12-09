package conversations

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	listLiveWait    = 3 * time.Second
	listLiveWorkers = 8
	listLiveRows    = 100
)

type ConversationListItem struct {
	Conversation
	Running          bool      `json:"running"`
	PendingQuestions int       `json:"pending_questions"`
	Model            *modelRef `json:"model"`
	Excerpt          string    `json:"excerpt,omitempty"`
	StateUnknown     bool      `json:"state_unknown"`
}

func plainItems(list []Conversation) []ConversationListItem {
	out := make([]ConversationListItem, len(list))
	for i, c := range list {
		out[i] = ConversationListItem{Conversation: c}
	}
	return out
}

func (s *Service) listItems(ctx context.Context, workspace, user int64, list []Conversation, archived, shared bool) ([]ConversationListItem, error) {
	items := plainItems(list)
	if s.agent == nil || len(items) == 0 {
		return items, nil
	}
	window := items[:min(len(items), listLiveRows)]
	if !archived {
		for i := range window {
			window[i].StateUnknown = true
		}
	}
	s.fillAll(ctx, user, items, archived)
	fresh, err := s.list(ctx, workspace, user, archived, shared)
	if err != nil {
		return nil, err
	}
	return stillReachable(items, fresh), nil
}

func stillReachable(items []ConversationListItem, fresh []Conversation) []ConversationListItem {
	byID := make(map[int64]ConversationListItem, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	out := make([]ConversationListItem, 0, len(fresh))
	for _, c := range fresh {
		item, ok := byID[c.ID]
		if ok && item.Owner.ID == c.Owner.ID && item.agentID == c.agentID && item.Role == c.Role {
			item.Conversation = c
			if c.Role != RoleOwner || strings.TrimSpace(c.Title) != "" {
				item.Excerpt = ""
			}
			out = append(out, item)
			continue
		}
		out = append(out, ConversationListItem{Conversation: c})
	}
	return out
}

func (s *Service) fillAll(ctx context.Context, user int64, items []ConversationListItem, archived bool) {
	ctx, cancel := context.WithTimeout(ctx, s.listWait)
	defer cancel()
	rt, err := s.agent(ctx)
	if err != nil {
		return
	}
	if source, ok := rt.(interface {
		FirstInputs(context.Context, []int64) (map[string]string, error)
	}); ok {
		for start := 0; start < len(items) && ctx.Err() == nil; start += listLiveRows {
			end := min(start+listLiveRows, len(items))
			var ids []int64
			for _, item := range items[start:end] {
				if item.Role == RoleOwner && strings.TrimSpace(item.Title) == "" {
					ids = append(ids, item.agentID)
				}
			}
			if len(ids) == 0 {
				continue
			}
			excerpts, err := source.FirstInputs(ctx, ids)
			if err != nil {
				break
			}
			for i := start; i < end; i++ {
				if items[i].Role == RoleOwner && strings.TrimSpace(items[i].Title) == "" {
					items[i].Excerpt = excerpts[strconv.FormatInt(items[i].agentID, 10)]
				}
			}
		}
	}
	if archived {
		return
	}
	items = items[:min(len(items), listLiveRows)]
	slots := make(chan struct{}, listLiveWorkers)
	var wg sync.WaitGroup
	for i := range items {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			s.fillLive(ctx, rt, user, &items[i])
		}()
	}
	wg.Wait()
}

func (s *Service) fillLive(ctx context.Context, rt Runtime, user int64, item *ConversationListItem) {
	if state, err := rt.Model(ctx, item.agentID); err == nil && state.Provider != "" {
		item.Model = &modelRef{Provider: state.Provider, ModelID: state.ModelID}
	}
	running, err := rt.Busy(ctx, item.agentID)
	if err != nil {
		return
	}
	if !running {
		item.StateUnknown = false
		return
	}
	item.Running = true
	if item.Role != RoleOwner || s.questions == nil {
		item.StateUnknown = false
		return
	}
	if asked, err := s.questions.Questions(ctx, user, item.ID); err == nil && ctx.Err() == nil {
		item.PendingQuestions = len(asked)
		item.StateUnknown = false
	}
}
