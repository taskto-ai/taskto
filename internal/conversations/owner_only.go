package conversations

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/db"
)

const ownerOnlySQL = `(owner_only_content = 1 OR EXISTS (SELECT 1 FROM skill_folders b WHERE b.conversation_id = conversations.id))`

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
	err := q.QueryRowContext(ctx, `SELECT `+ownerOnlySQL+` OR owner_only_scan = 1 FROM conversations WHERE id = ?`, id).Scan(&held)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return held, err
}

func inheritContentMarks(ctx context.Context, tx *sql.Tx, from, to int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE conversations SET owner_only_content = 1
		WHERE id = ?1 AND (SELECT `+ownerOnlySQL+` FROM conversations WHERE id = ?2)`, to, from)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE conversations SET owner_only_scan = 1
		WHERE id = ?1 AND owner_only_content = 0
		AND EXISTS (SELECT 1 FROM conversations f WHERE f.id = ?2 AND f.owner_only_scan = 1)`, to, from)
	if err != nil {
		return err
	}
	if err := inheritPrivateReads(ctx, tx, from, to); err != nil {
		return err
	}
	return inheritAccountContent(ctx, tx, from, to)
}

type Receipt struct {
	Refused   bool
	OwnerOnly bool
	Unsettled []int64
}

func (s *Service) ReceiveText(ctx context.Context, p Principal, sources ...int64) (Receipt, error) {
	private, unsettled, err := s.judgeSources(ctx, p.Conversation, sources)
	if err != nil {
		return Receipt{}, err
	}
	given := slices.DeleteFunc(slices.Clone(sources), func(id int64) bool { return slices.Contains(unsettled, id) })
	if err := s.receivePrivateReads(ctx, p.Conversation, given); err != nil {
		return Receipt{}, err
	}
	if !private {
		return s.withoutUnsettled(ctx, p.Conversation, unsettled)
	}
	marked, err := markPrivate(ctx, s.db, p, true)
	if err != nil {
		return Receipt{}, err
	}
	return Receipt{Refused: !marked, OwnerOnly: marked}, nil
}

func (s *Service) withoutUnsettled(ctx context.Context, receiver int64, unsettled []int64) (Receipt, error) {
	if len(unsettled) == 0 {
		return Receipt{}, nil
	}
	var markedAlready bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations WHERE id = ?1 AND owner_only_content = 1
		AND NOT EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = ?1))`, receiver).Scan(&markedAlready)
	if err != nil || markedAlready {
		return Receipt{}, err
	}
	return Receipt{Unsettled: unsettled}, nil
}

func (s *Service) judgeSources(ctx context.Context, receiver int64, sources []int64) (private bool, unsettled []int64, err error) {
	limited, cancel := context.WithTimeout(ctx, s.linkWait)
	defer cancel()
	for _, id := range sources {
		if id == receiver {
			continue
		}
		held, err := s.countsAsOwnerOnly(limited, id, receiver)
		if ctx.Err() != nil {
			return false, nil, ctx.Err()
		}
		if err != nil {
			slog.WarnContext(ctx, "conversations: whether a conversation holds private text can't be told now", "conversation", id, "err", err)
			unsettled = append(unsettled, id)
			continue
		}
		if held {
			return true, nil, nil
		}
	}
	return false, unsettled, nil
}

func (s *Service) countsAsOwnerOnly(ctx context.Context, id, receiver int64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.linkWait)
	defer cancel()
	pending, marked, err := s.legacyState(ctx, id)
	if err != nil || marked {
		return marked, err
	}
	var rt Runtime
	if pending {
		s.forgetHistory(id)
		if rt, err = s.transcriptRuntime(ctx); err != nil {
			return false, err
		}
	}
	return s.privateSource(ctx, rt, id, map[int64]bool{receiver: true})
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
