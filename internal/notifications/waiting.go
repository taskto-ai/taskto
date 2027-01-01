package notifications

import (
	"context"
	"time"

	"taskto.ai/taskto/internal/suspension"
	"taskto.ai/taskto/internal/waiting"
)

const assistantRequestLife = 24 * time.Hour

func pendingAssistantRequestSQL(columns, condition string) string {
	return `SELECT ` + columns + ` FROM assistant_starts a
 JOIN access_tokens t ON t.id=a.token_id AND t.scope_revision=a.revision
 JOIN users u ON u.id=t.user_id AND u.disabled_at IS NULL
 JOIN memberships m ON m.user_id=t.user_id AND m.workspace_id=t.workspace_id
 WHERE t.user_id=? AND t.workspace_id=? AND a.state='pending'
 AND a.expires_at>? AND (t.expires_at IS NULL OR t.expires_at>?) AND t.created_at>? AND ` + AssistantRequestSQL(`t`, `a`) + condition
}

const routineAsItWas = ` AND (json_extract(a.request,'$.routine') IS NULL OR EXISTS (SELECT 1 FROM routines r
  WHERE r.id=CAST(json_extract(a.request,'$.routine') AS INTEGER) AND r.version=CAST(json_extract(a.request,'$.version') AS INTEGER)
  AND r.owner_id=t.user_id AND r.workspace_id=t.workspace_id))
 ORDER BY a.id`

func (s *Service) WaitingSource() waiting.Source {
	return waiting.Source{Kind: waiting.KindAssistantRequest, Read: s.waitingRequests}
}

func (s *Service) waitingRequests(ctx context.Context, workspace, user int64) (waiting.List, error) {
	if suspended, err := suspension.Is(ctx, s.db, workspace); err != nil || suspended {
		return waiting.List{}, err
	}
	rows, err := s.db.QueryContext(ctx, pendingAssistantRequestSQL(`a.id,t.name,min(a.expires_at,coalesce(t.expires_at,a.expires_at)),a.expires_at,t.created_at`, routineAsItWas), user, workspace, s.now(), s.now(), s.tokenBorn())
	if err != nil {
		return waiting.List{}, err
	}
	defer rows.Close()
	var out waiting.List
	for rows.Next() {
		var id int64
		var expires, requestEnds, tokenMade string
		item := waiting.Item{Kind: waiting.KindAssistantRequest, Count: 1, Target: waiting.Target{Section: "notifications"}}
		if err := rows.Scan(&id, &item.Title, &expires, &requestEnds, &tokenMade); err != nil {
			return waiting.List{}, err
		}
		until, err := time.Parse(time.RFC3339, expires)
		if err != nil {
			return waiting.List{}, err
		}
		ends, err := time.Parse(time.RFC3339, requestEnds)
		if err != nil {
			return waiting.List{}, err
		}
		if age := s.tokenAge(); age > 0 {
			made, err := time.Parse(time.RFC3339, tokenMade)
			if err != nil {
				return waiting.List{}, err
			}
			if over := made.Add(age); over.Before(until) {
				until = over
			}
		}
		since := ends.Add(-assistantRequestLife)
		item.ID, item.Since, item.Until = waiting.ItemID(item.Kind, id), &since, &until
		out.Items = append(out.Items, item)
	}
	return out, rows.Err()
}
