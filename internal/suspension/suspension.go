package suspension

import (
	"context"
	"database/sql"
)

type Querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func PendingSQL(workspaceColumn string) string {
	return `EXISTS (SELECT 1 FROM workspace_deletions wd WHERE wd.workspace_id = ` + workspaceColumn + ` AND wd.state IN ('requested', 'purging'))`
}

func NotSuspendedSQL(workspaceColumn string) string {
	return `NOT ` + PendingSQL(workspaceColumn)
}

func Is(ctx context.Context, q Querier, workspace int64) (bool, error) {
	var suspended bool
	err := q.QueryRowContext(ctx, `SELECT `+PendingSQL(`?`), workspace).Scan(&suspended)
	return suspended, err
}
