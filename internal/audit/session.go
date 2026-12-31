package audit

import (
	"context"
	"database/sql"
)

type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func OfFoundSignIn(ctx context.Context, q Querier, user, found int64, limit int) ([]Row, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+rowColumns+` FROM audit_events
		WHERE session IN (SELECT s.session FROM found_sign_in_sessions s JOIN found_sign_ins f ON f.id = s.found_id
				WHERE f.id = ? AND f.user_id = ?)
			AND actor_id = ? AND actor_kind = ?
		ORDER BY id DESC LIMIT ?`, found, user, user, ActorUser, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []Row{}
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		all = append(all, r)
	}
	return all, rows.Err()
}
