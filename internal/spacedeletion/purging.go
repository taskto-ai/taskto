package spacedeletion

import (
	"context"
	"database/sql"
)

type Querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func Purging(ctx context.Context, q Querier, space, generation int64) (bool, error) {
	var purging bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM space_deletions WHERE space_id = ? AND space_generation = ? AND state IN (?, ?))`,
		space, generation, StatePurging, StatePurged).Scan(&purging)
	return purging, err
}
