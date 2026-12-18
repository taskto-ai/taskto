package conversations

import (
	"context"
	"database/sql"
	"errors"
)

type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

var errOwnerOnlyContent = errors.New("conversation holds content only its owner may read")

func MarkOwnerOnly(ctx context.Context, db Execer, id int64) (bool, error) {
	res, err := db.ExecContext(ctx, `UPDATE conversations SET owner_only_content = 1
		WHERE id = ?1 AND NOT EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = ?1)`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func holdsOwnerOnly(ctx context.Context, q Querier, id int64) (bool, error) {
	var held bool
	err := q.QueryRowContext(ctx, `SELECT owner_only_content = 1 FROM conversations WHERE id = ?`, id).Scan(&held)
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

func IsOwnerOnlyTool(name string) bool {
	return IsFileSourceTool(name) || name == "browser_tabs" || name == "browser_snapshot"
}
