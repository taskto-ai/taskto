package conversations

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"taskto.ai/taskto/internal/db"
)

var errOwnerOnlyContent = errors.New("conversation holds content only its owner may read")

func MarkOwnerOnly(ctx context.Context, sqlDB *sql.DB, p Principal) (bool, error) {
	return markPrivate(ctx, sqlDB, p, false)
}

func markPrivate(ctx context.Context, sqlDB *sql.DB, p Principal, toolsHeldToo bool) (bool, error) {
	var marked bool
	err := db.Durable(ctx, sqlDB, func(ctx context.Context, conn *sql.Conn) error {
		res, err := conn.ExecContext(ctx, `UPDATE conversations SET owner_only_content = 1
			WHERE id = ?1 AND workspace_id = ?2 AND owner_id = ?3
			AND trashed_at IS NULL AND archived_at IS NULL AND (tools_held = 0 OR ?4)
			AND NOT EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = ?1)
			AND EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
			            WHERE m.workspace_id = ?2 AND m.user_id = ?3 AND u.disabled_at IS NULL)`,
			p.Conversation, p.Workspace, p.User, toolsHeldToo)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		marked = n == 1
		return err
	})
	return marked, err
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func markUnshared(ctx context.Context, e execer, id int64) (bool, error) {
	res, err := e.ExecContext(ctx, `UPDATE conversations SET owner_only_content = 1
		WHERE id = ?1 AND NOT EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = ?1)`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func markCited(ctx context.Context, e execer, id int64, cited bool) error {
	if !cited {
		return nil
	}
	marked, err := markUnshared(ctx, e, id)
	if err == nil && !marked {
		return ErrCitesPrivateFile
	}
	return err
}

func holdsOwnerOnly(ctx context.Context, q Querier, id int64) (bool, error) {
	var held bool
	err := q.QueryRowContext(ctx, `SELECT owner_only_content = 1 OR owner_only_scan = 1 FROM conversations WHERE id = ?`, id).Scan(&held)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return held, err
}

func inheritContentMarks(ctx context.Context, tx *sql.Tx, from, to int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE conversations SET owner_only_content = 1
		WHERE id = ?1 AND EXISTS (SELECT 1 FROM conversations f WHERE f.id = ?2 AND f.owner_only_content = 1)`, to, from)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE conversations SET owner_only_scan = 1
		WHERE id = ?1 AND owner_only_content = 0
		AND EXISTS (SELECT 1 FROM conversations f WHERE f.id = ?2 AND f.owner_only_scan = 1)`, to, from)
	if err != nil {
		return err
	}
	return inheritAccountContent(ctx, tx, from, to)
}

type Receipt struct {
	Refused   bool
	OwnerOnly bool
}

func (s *Service) ReceiveText(ctx context.Context, p Principal, sources ...int64) (Receipt, error) {
	held, err := s.anyOwnerOnly(ctx, p.Conversation, sources)
	if err != nil || !held {
		return Receipt{}, err
	}
	marked, err := markPrivate(ctx, s.db, p, true)
	if err != nil {
		return Receipt{}, err
	}
	return Receipt{Refused: !marked, OwnerOnly: marked}, nil
}

func (s *Service) anyOwnerOnly(ctx context.Context, receiver int64, sources []int64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.linkWait)
	defer cancel()
	for _, id := range sources {
		if id == receiver {
			continue
		}
		c := Conversation{ID: id}
		err := s.db.QueryRowContext(ctx, `SELECT workspace_id, owner_id, agent_id FROM conversations WHERE id = ?`, id).Scan(&c.WorkspaceID, &c.Owner.ID, &c.agentID)
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		c.viewer = c.Owner.ID
		if s.countsAsOwnerOnly(ctx, c) {
			return true, nil
		}
	}
	return false, nil
}

func privateToolResult(role, tool string, failed bool) bool {
	return role == "toolResult" && !failed && (IsFileSourceTool(tool) || IsAccountTool(tool) || isConnectorAnswer(tool))
}

func IsFileSourceTool(name string) bool {
	return name == "read_file" || name == "search_files"
}

func IsBrowserPageTool(name string) bool {
	switch name {
	case "browser_tabs", "browser_open", "browser_navigate", "browser_snapshot", "browser_click", "browser_type", "browser_press", "browser_help":
		return true
	}
	return false
}

func isConnectorAnswer(name string) bool { return strings.HasPrefix(name, "team_answer_") }

func IsOwnerOnlyTool(name string) bool {
	return isConnectorAnswer(name) || IsAccountTool(name) || IsFileSourceTool(name) || IsBrowserPageTool(name)
}
