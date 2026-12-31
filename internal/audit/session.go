package audit

import (
	"context"
	"database/sql"
)

type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

const ofFoundSignIn = `session IN (SELECT s.session FROM found_sign_in_sessions s JOIN found_sign_ins f ON f.id = s.found_id
		WHERE f.id = ? AND f.user_id = ?)
	AND actor_id = ? AND actor_kind = ?`

type ActionCount struct {
	Action string
	Events int64
}

func CountFoundSignIn(ctx context.Context, q Querier, user, found int64) ([]ActionCount, error) {
	rows, err := q.QueryContext(ctx, `SELECT action, count(*) FROM audit_events WHERE `+ofFoundSignIn+`
		GROUP BY action ORDER BY max(id) DESC`, found, user, user, ActorUser)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []ActionCount{}
	for rows.Next() {
		var c ActionCount
		if err := rows.Scan(&c.Action, &c.Events); err != nil {
			return nil, err
		}
		all = append(all, c)
	}
	return all, rows.Err()
}

func OfFoundSignIn(ctx context.Context, q Querier, user, found int64, action string, before int64, limit int) ([]Row, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+rowColumns+` FROM audit_events WHERE `+ofFoundSignIn+`
		AND action = ? AND id < ? ORDER BY id DESC LIMIT ?`, found, user, user, ActorUser, action, before, limit)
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
