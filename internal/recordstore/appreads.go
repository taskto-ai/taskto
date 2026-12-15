package recordstore

import (
	"context"
	"database/sql"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/recordaccess"
)

const (
	AppCollectionJoin = `JOIN record_collections c ON c.id = r.collection_id AND c.app_id IS NOT NULL AND c.name = '` + AppCollection + `'`
	AppRecordsFrom    = `records r ` + AppCollectionJoin
	AppHistoryFrom    = `record_history h JOIN record_collections c ON c.id = h.collection_id AND c.app_id IS NOT NULL AND c.name = '` + AppCollection + `'`
)

type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func CountApp(ctx context.Context, q Querier, appID int64, d recordaccess.Decision) (int, error) {
	var n int
	switch d.Scope {
	case access.ScopeAll:
		err := q.QueryRowContext(ctx, `SELECT count(*) FROM `+AppRecordsFrom+` WHERE c.app_id = ? AND r.deleted_at IS NULL`, appID).Scan(&n)
		return n, err
	case access.ScopeOwn:
		err := q.QueryRowContext(ctx, `SELECT count(*) FROM `+AppRecordsFrom+` WHERE c.app_id = ? AND r.deleted_at IS NULL AND r.created_by = ?`, appID, d.UserID).Scan(&n)
		return n, err
	}
	return 0, nil
}

type AppCount struct{ All, Own int }

func AppCounts(ctx context.Context, q Querier, spaceID, userID int64) (map[int64]AppCount, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT c.app_id, count(*), coalesce(sum(r.created_by = ?), 0)
		FROM `+AppRecordsFrom+` JOIN apps a ON a.id = c.app_id
		WHERE a.space_id = ? AND r.deleted_at IS NULL GROUP BY c.app_id`, userID, spaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[int64]AppCount{}
	for rows.Next() {
		var id int64
		var c AppCount
		if err := rows.Scan(&id, &c.All, &c.Own); err != nil {
			return nil, err
		}
		counts[id] = c
	}
	return counts, rows.Err()
}
