package memory

import (
	"context"
	"time"

	"taskto.ai/taskto/internal/waiting"
)

func (s *Service) WaitingSource() waiting.Source {
	return waiting.Source{Kind: waiting.KindMemory, Read: s.waitingProposals}
}

func (s *Service) waitingProposals(ctx context.Context, workspace, user int64) (waiting.List, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.title, c.created_at, count(*), min(p.created_at)
		FROM memory_proposals p JOIN conversations c ON c.id = p.conversation_id
		WHERE p.state = ?1 AND p.workspace_id = ?2 AND p.user_id = ?3 AND `+enabledWhere+` AND `+privateChat+`
		GROUP BY c.id ORDER BY c.id`, Pending, workspace, user)
	if err != nil {
		return waiting.List{}, err
	}
	defer func() { _ = rows.Close() }()
	var out waiting.List
	for rows.Next() {
		var id int64
		var since string
		item := waiting.Item{Kind: waiting.KindMemory}
		if err := rows.Scan(&id, &item.Title, &item.CreatedAt, &item.Count, &since); err != nil {
			return waiting.List{}, err
		}
		at, err := time.Parse(time.RFC3339, since)
		if err != nil {
			return waiting.List{}, err
		}
		item.ID, item.Target, item.Since = waiting.ItemID(item.Kind, id), waiting.Chat(id), &at
		out.Items = append(out.Items, item)
	}
	return out, rows.Err()
}
