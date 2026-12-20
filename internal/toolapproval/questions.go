package toolapproval

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const MaxQuestionsShown = MaxPendingPerChat

type Waiting struct {
	ID        string
	Tool      string
	Class     string
	Summary   string
	AskedAt   time.Time
	ExpiresAt time.Time
}

const waitingQuery = `SELECT a.id, a.tool, a.class, a.summary, a.created_at, a.expires_at
	FROM agent_tool_approvals a
	JOIN conversations c ON c.id = a.conversation_id AND c.workspace_id = a.workspace_id AND c.owner_id = a.user_id
	WHERE a.user_id = ? AND a.conversation_id = ? AND a.state = 'pending' AND a.expires_at > ?
		AND c.trashed_at IS NULL AND c.archived_at IS NULL AND c.tools_held = 0
		AND NOT EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id AND cm.role = 'participant')
		AND EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
			WHERE m.workspace_id = c.workspace_id AND m.user_id = c.owner_id AND u.disabled_at IS NULL)
	ORDER BY a.created_at, a.id LIMIT ?`

func (s *Store) Waiting(ctx context.Context, user, conversation int64) ([]Waiting, error) {
	rows, err := s.db.QueryContext(ctx, waitingQuery, user, conversation, s.clock().UnixMilli(), MaxQuestionsShown)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Waiting
	for rows.Next() {
		var p Waiting
		var asked, expires int64
		if err := rows.Scan(&p.ID, &p.Tool, &p.Class, &p.Summary, &asked, &expires); err != nil {
			return nil, err
		}
		p.AskedAt, p.ExpiresAt = time.UnixMilli(asked).UTC(), time.UnixMilli(expires).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) Reply(ctx context.Context, user, conversation int64, id string, allow bool) error {
	if !IsID(id) {
		return ErrNotFound
	}
	var workspace int64
	err := s.db.QueryRowContext(ctx, `SELECT workspace_id FROM conversations WHERE id = ? AND owner_id = ?`, conversation, user).Scan(&workspace)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return s.Answer(ctx, workspace, user, conversation, id, allow)
}
