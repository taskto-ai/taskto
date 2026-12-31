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

type FoundEvent struct {
	Row
	Conversation *int64
}

func OfFoundSignIn(ctx context.Context, q Querier, user, found int64, action string, before int64, limit int) ([]FoundEvent, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+rowColumns+`, conversation_id FROM audit_events WHERE `+ofFoundSignIn+`
		AND action = ? AND id < ? ORDER BY id DESC LIMIT ?`, found, user, user, ActorUser, action, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []FoundEvent{}
	for rows.Next() {
		var e FoundEvent
		if e.Row, err = scan(rows, &e.Conversation); err != nil {
			return nil, err
		}
		all = append(all, e)
	}
	return all, rows.Err()
}
