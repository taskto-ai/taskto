package retention

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const StampFormat = "2006-01-02T15:04:05.000Z"

type Counter interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type Decision struct {
	Setting  string
	Keep     time.Duration
	AsOf     time.Time
	Revision int64
}

type GraceReader func(ctx context.Context, q Querier) (time.Duration, error)

type Policy func(ctx context.Context, q Querier) (Decision, error)

func Fixed(keep time.Duration) Policy {
	return func(context.Context, Querier) (Decision, error) { return Decision{Keep: keep}, nil }
}

func (d Decision) Off() bool { return d.Keep <= 0 }

func (d Decision) Cutoff(now time.Time) time.Time {
	at := now
	if !d.AsOf.IsZero() && d.AsOf.Before(now) {
		at = d.AsOf
	}
	return at.Add(-d.Keep)
}

func (d Decision) End(ctx context.Context, q Querier, now time.Time) error {
	if d.Revision == 0 || now.Before(d.AsOf) {
		return nil
	}
	_, err := q.ExecContext(ctx, `DELETE FROM retention_transitions WHERE setting = ? AND revision = ?`, d.Setting, d.Revision)
	return err
}

func Stamp(t time.Time) string { return t.UTC().Format(StampFormat) }

func Pending(ctx context.Context, q Querier, setting string) (time.Time, int64, error) {
	var asOf string
	var revision int64
	err := q.QueryRowContext(ctx, `SELECT as_of, revision FROM retention_transitions WHERE setting = ?`, setting).Scan(&asOf, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, 0, nil
	}
	if err != nil {
		return time.Time{}, 0, err
	}
	at, err := time.Parse(StampFormat, asOf)
	return at, revision, err
}

func Record(ctx context.Context, q Querier, setting string, at time.Time) error {
	_, err := q.ExecContext(ctx, `INSERT INTO retention_transitions (setting, as_of, revision) VALUES (?, ?, 1)
		ON CONFLICT (setting) DO UPDATE SET as_of = excluded.as_of, revision = revision + 1`, setting, Stamp(at))
	return err
}
