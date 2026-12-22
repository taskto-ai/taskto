package removals

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"

	"taskto.ai/taskto/internal/db"
)

const outboxQuery = `SELECT id, kind, coalesce(workspace_id, 0), user_id, coalesce(target, 0), coalesce(generation, 0), at
	FROM removals_outbox ORDER BY id`

func outboxRecords(rows [][]driver.Value) ([]Record, error) {
	out := make([]Record, 0, len(rows))
	for _, row := range rows {
		if len(row) != 7 {
			return nil, errors.New("removals: an outbox row of the wrong shape")
		}
		var r Record
		ints := []*int64{&r.Seq, nil, &r.Workspace, &r.User, &r.Target, &r.Generation}
		for i, p := range ints {
			if p == nil {
				continue
			}
			v, ok := row[i].(int64)
			if !ok {
				return nil, fmt.Errorf("removals: outbox column %d isn't a number", i)
			}
			*p = v
		}
		kind, ok := textOf(row[1])
		if !ok {
			return nil, errors.New("removals: an outbox row's kind isn't text")
		}
		at, ok := textOf(row[6])
		if !ok {
			return nil, errors.New("removals: an outbox row's time isn't text")
		}
		r.Kind, r.At = Kind(kind), at
		if err := r.check(); err != nil {
			return nil, fmt.Errorf("removals: outbox row %d: %w", r.Seq, err)
		}
		out = append(out, r)
	}
	return out, nil
}

func textOf(v driver.Value) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case []byte:
		return string(t), true
	}
	return "", false
}

type Recorder struct {
	log   *Log
	ready chan struct{}
}

func NewRecorder() *Recorder { return &Recorder{ready: make(chan struct{})} }

func (r *Recorder) started() bool {
	select {
	case <-r.ready:
		return true
	default:
		return false
	}
}

func (r *Recorder) BeforeCommit(_ context.Context, c db.TxConn) error {
	if !r.started() {
		return nil
	}
	rows, err := c.Query(outboxQuery)
	if err != nil || len(rows) == 0 {
		return err
	}
	recs, err := outboxRecords(rows)
	if err != nil {
		return err
	}
	through := recs[len(recs)-1].Seq
	if r.log != nil {
		numbered, err := r.log.AppendNumbered(recs)
		if err != nil {
			return fmt.Errorf("removals: write the removals log: %w", err)
		}
		if last := numbered[len(numbered)-1].Seq; last > through {
			if _, err := c.Exec(`UPDATE sqlite_sequence SET seq = ? WHERE name = 'removals_outbox'`, last); err != nil {
				return err
			}
		}
	}
	_, err = c.Exec(`DELETE FROM removals_outbox WHERE id <= ?`, through)
	return err
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func Counter(ctx context.Context, q querier) (int64, error) {
	var seq int64
	err := q.QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name = 'removals_outbox'`).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) || noSuchTable(err) {
		return 0, nil
	}
	return seq, err
}

func Installation(ctx context.Context, q querier) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT installation FROM cli_installation WHERE id = 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("removals: the database has no installation")
	}
	return id, err
}

func noSuchTable(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no such table")
}

func pending(ctx context.Context, q querier) (bool, error) {
	_, found, err := firstWaiting(ctx, q)
	return found, err
}

func firstWaiting(ctx context.Context, q querier) (id int64, found bool, err error) {
	var first sql.NullInt64
	err = q.QueryRowContext(ctx, `SELECT min(id) FROM removals_outbox`).Scan(&first)
	return first.Int64, first.Valid, err
}
