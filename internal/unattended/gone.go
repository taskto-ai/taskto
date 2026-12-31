package unattended

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

const onPairedComputer = `EXISTS (SELECT 1 FROM node_turns t JOIN nodes n ON n.id = t.node_id
	WHERE t.turn_id = unattended_turns.turn AND n.removed_at IS NULL)`

type Unconfirmed struct {
	Turns       int
	Workspaces  int
	OnComputers int
}

func CountUnconfirmed(ctx context.Context, q Querier) (Unconfirmed, error) {
	var u Unconfirmed
	err := q.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE NOT paired), count(DISTINCT CASE WHEN NOT paired THEN workspace_id END), count(*) FILTER (WHERE paired)
		FROM (SELECT workspace_id, `+onPairedComputer+` AS paired FROM unattended_turns WHERE state <> 'ended' AND waits = 0)`).
		Scan(&u.Turns, &u.Workspaces, &u.OnComputers)
	return u, err
}

func WaitsForWorker(ctx context.Context, q Querier, workspace int64) (bool, error) {
	var waits bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM unattended_turns WHERE workspace_id = ? AND state <> 'ended' AND waits = 0 AND NOT `+onPairedComputer+`)`, workspace).Scan(&waits)
	return waits, err
}

func DeclareGone(ctx context.Context, tx *sql.Tx, kindOf func(name string) Kind, now time.Time) (int, error) {
	open, err := list(tx.QueryContext(ctx, `SELECT `+columns+` FROM unattended_turns WHERE state <> 'ended' AND waits = 0 AND NOT `+onPairedComputer+` ORDER BY id`))
	if err != nil {
		return 0, err
	}
	for _, r := range open {
		if err := declareGone(ctx, tx, kindOf(r.Kind), r, now); err != nil {
			return 0, err
		}
	}
	return len(open), nil
}

func declareGone(ctx context.Context, tx *sql.Tx, kind Kind, r Row, now time.Time) error {
	r.Launches = max(r.Launches, 1)
	if r.StopReason == "" {
		r.StopReason = ReasonUnknown
	}
	if _, err := tx.ExecContext(ctx, `UPDATE unattended_turns SET state = 'ended', gone = 1, launches = ?, stop_reason = ?, ended_at = ? WHERE turn = ?`,
		r.Launches, r.StopReason, now.UnixMilli(), r.Turn); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO unattended_gone_stops (turn, user_id, identity, declared_at) VALUES (?, ?, ?, ?)`,
		r.Turn, r.User, r.Identity, now.UnixMilli()); err != nil {
		return err
	}
	return record(ctx, tx, kind, r, Outcome{})
}

func IsGone(ctx context.Context, q Querier, turn string) (bool, error) {
	var gone bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM unattended_turns WHERE turn = ?1 AND gone = 1)
		OR EXISTS (SELECT 1 FROM unattended_gone_stops WHERE turn = ?1)`, turn).Scan(&gone)
	return gone, err
}

type GoneStop struct {
	Turn     string
	User     int64
	Identity string
}

func GoneStops(ctx context.Context, q Querier, limit int) ([]GoneStop, error) {
	rows, err := q.QueryContext(ctx, `SELECT turn, user_id, identity FROM unattended_gone_stops ORDER BY tried_at, turn LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []GoneStop
	for rows.Next() {
		var g GoneStop
		if err := rows.Scan(&g.Turn, &g.User, &g.Identity); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func GoneStopsTried(ctx context.Context, e Execer, confirmed, waiting []string, now time.Time) error {
	if len(confirmed) > 0 {
		names, err := json.Marshal(confirmed)
		if err != nil {
			return err
		}
		if _, err := e.ExecContext(ctx, `DELETE FROM unattended_gone_stops WHERE turn IN (SELECT value FROM json_each(?))`, string(names)); err != nil {
			return err
		}
	}
	if len(waiting) == 0 {
		return nil
	}
	names, err := json.Marshal(waiting)
	if err != nil {
		return err
	}
	_, err = e.ExecContext(ctx, `UPDATE unattended_gone_stops SET tried_at = ? WHERE turn IN (SELECT value FROM json_each(?))`, now.UnixMilli(), string(names))
	return err
}
