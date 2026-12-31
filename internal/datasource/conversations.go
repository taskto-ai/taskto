package datasource

import (
	"context"
	"slices"
	"time"

	"taskto.ai/taskto/internal/conversations"
)

const (
	recentConversations = 20
	conversationDays    = 30
	dayLayout           = "2006-01-02"
)

type ConversationReader interface {
	Recent(ctx context.Context, workspace, user int64, limit int) ([]conversations.Conversation, error)
	RecentForToken(ctx context.Context, workspace, user int64, limit int) ([]conversations.Conversation, error)
	Counts(ctx context.Context, workspace, user int64, since time.Time) (open, archived int, byDay map[string]int, err error)
}

var conversationsSpec = Spec{
	Scope: ScopeViewer,
	Outputs: map[string]string{
		"recent":         "list",
		"count_open":     "number",
		"count_archived": "number",
		"by_day":         "series",
	},
	Items: map[string][]string{"recent": {"id", "title", "updated_at", "created_at"}},
}

func (s Sources) conversations(ctx context.Context, v Viewer, outputs []string) (map[string]any, error) {
	if s.Conversations == nil {
		return nil, ErrUnavailable
	}
	out := map[string]any{}
	if slices.Contains(outputs, "recent") {
		recent := s.Conversations.RecentForToken
		if v.Session {
			recent = s.Conversations.Recent
		}
		list, err := recent(ctx, v.WorkspaceID, v.UserID, recentConversations)
		if err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(list))
		for _, c := range list {
			items = append(items, map[string]any{"id": c.ID, "title": c.Title, "updated_at": c.UpdatedAt, "created_at": c.CreatedAt})
		}
		out["recent"] = items
	}
	if !slices.Contains(outputs, "count_open") && !slices.Contains(outputs, "count_archived") && !slices.Contains(outputs, "by_day") {
		return out, nil
	}
	today := s.now().UTC().Truncate(24 * time.Hour)
	first := today.AddDate(0, 0, 1-conversationDays)
	open, archived, byDay, err := s.Conversations.Counts(ctx, v.WorkspaceID, v.UserID, first)
	if err != nil {
		return nil, err
	}
	out["count_open"], out["count_archived"] = open, archived
	out["by_day"] = perDay(first, byDay)
	return out, nil
}

func perDay(first time.Time, counts map[string]int) map[string]any {
	days := make([]map[string]any, 0, conversationDays)
	values := make([]float64, 0, conversationDays)
	for i := range conversationDays {
		key := first.AddDate(0, 0, i).Format(dayLayout)
		days = append(days, map[string]any{"key": key, "label": key})
		values = append(values, float64(counts[key]))
	}
	return map[string]any{
		"x":      days,
		"series": []map[string]any{{"key": "", "label": "", "values": values}},
	}
}
