package conversations

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/db"
)

var errOwnerOnlyContent = errors.New("conversation holds content only its owner may read")

func MarkOwnerOnly(ctx context.Context, sqlDB *sql.DB, p Principal, reads ...ConversationFileRead) (bool, error) {
	var marked bool
	err := db.Durable(ctx, sqlDB, func(ctx context.Context, conn *sql.Conn) error {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		res, err := tx.ExecContext(ctx, `UPDATE conversations SET owner_only_content = 1
			WHERE id = ?1 AND workspace_id = ?2 AND owner_id = ?3
			AND trashed_at IS NULL AND archived_at IS NULL AND tools_held = 0
			AND NOT EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = ?1)
			AND EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
			            WHERE m.workspace_id = ?2 AND m.user_id = ?3 AND u.disabled_at IS NULL)`,
			p.Conversation, p.Workspace, p.User)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return nil
		}
		if err := recordFileReads(ctx, tx, p.Conversation, reads); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		marked = true
		return nil
	})
	return marked, err
}

func holdsOwnerOnly(ctx context.Context, q Querier, id int64) (bool, error) {
	var held bool
	err := q.QueryRowContext(ctx, `SELECT owner_only_content = 1 OR owner_only_scan = 1 FROM conversations WHERE id = ?`, id).Scan(&held)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return held, err
}

func privateToolResult(role, tool string, failed bool) bool {
	return role == "toolResult" && !failed && IsFileSourceTool(tool)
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

func IsOwnerOnlyTool(name string) bool {
	return IsFileSourceTool(name) || IsBrowserPageTool(name)
}
