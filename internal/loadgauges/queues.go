package loadgauges

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"taskto.ai/taskto/internal/loadstats"
)

const (
	timeLayout   = "2006-01-02T15:04:05.000Z"
	JobScanLimit = 10000
	pendingJobs  = `SELECT kind, count(*), coalesce(sum(due <= ?1), 0), min(due) FROM (
 SELECT kind, coalesce(retry_at, run_at) AS due FROM scheduled_jobs WHERE state = 'pending'
 ORDER BY coalesce(retry_at, run_at), id LIMIT ?2) GROUP BY kind`
	runningJobs = `SELECT kind, count(*), coalesce(sum(lease_until <= ?1), 0), min(lease_until)
 FROM scheduled_jobs WHERE state = 'running' GROUP BY kind`
	queueTable = `SELECT state, count(*),
 coalesce(sum(CASE state WHEN 'pending' THEN next_attempt_at <= ?1 ELSE lease_until <= ?1 END), 0),
 min(CASE state WHEN 'pending' THEN next_attempt_at ELSE lease_until END)
 FROM %s WHERE state IN ('pending', 'running') GROUP BY state`
)

var queueTables = map[string]string{
	"app_effects":          "app_effects",
	"integration_events":   "integration_events",
	"integration_messages": "integration_messages",
}

func QueueQuery(table string) string {
	return strings.Replace(queueTable, "%s", table, 1)
}

func Queues(db *sql.DB, kinds func() []string) func(context.Context, time.Time) (loadstats.Queues, error) {
	return func(ctx context.Context, now time.Time) (loadstats.Queues, error) {
		stamp := now.UTC().Format(timeLayout)
		out := loadstats.Queues{Jobs: []loadstats.JobQueue{}}
		names := kinds()
		slices.Sort(names)
		byKind := make(map[string]*loadstats.JobQueue, len(names))
		for _, k := range names {
			out.Jobs = append(out.Jobs, loadstats.JobQueue{Kind: k})
		}
		for i := range out.Jobs {
			byKind[out.Jobs[i].Kind] = &out.Jobs[i]
		}
		var total int64
		for _, step := range []struct {
			query   string
			args    []any
			pending bool
		}{
			{pendingJobs, []any{stamp, JobScanLimit + 1}, true},
			{runningJobs, []any{stamp}, false},
		} {
			rows, err := db.QueryContext(ctx, step.query, step.args...)
			if err != nil {
				return loadstats.Queues{}, err
			}
			for rows.Next() {
				var kind string
				var count, overdue int64
				var oldest sql.NullString
				if err := rows.Scan(&kind, &count, &overdue, &oldest); err != nil {
					_ = rows.Close()
					return loadstats.Queues{}, err
				}
				if step.pending {
					total += count
				}
				q := byKind[kind]
				if q == nil {
					continue
				}
				if step.pending {
					q.Pending += count
				} else {
					q.Running += count
				}
				q.Overdue += overdue
				if overdue > 0 {
					q.OldestDueSeconds = max(q.OldestDueSeconds, age(now, oldest))
				}
			}
			if err := rows.Close(); err != nil {
				return loadstats.Queues{}, err
			}
			if err := rows.Err(); err != nil {
				return loadstats.Queues{}, err
			}
		}
		out.JobsTruncated = total > JobScanLimit
		for name, dst := range map[string]*loadstats.Queue{
			"app_effects":          &out.AppEffects,
			"integration_events":   &out.IntegrationEvents,
			"integration_messages": &out.IntegrationMessages,
		} {
			if err := readQueue(ctx, db, queueTables[name], stamp, now, dst); err != nil {
				return loadstats.Queues{}, err
			}
		}
		return out, nil
	}
}

func readQueue(ctx context.Context, db *sql.DB, table, stamp string, now time.Time, dst *loadstats.Queue) error {
	rows, err := db.QueryContext(ctx, QueueQuery(table), stamp)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var state string
		var count, overdue int64
		var oldest sql.NullString
		if err := rows.Scan(&state, &count, &overdue, &oldest); err != nil {
			return err
		}
		if state == "pending" {
			dst.Pending = count
		} else {
			dst.Running = count
		}
		dst.Overdue += overdue
		if overdue > 0 {
			dst.OldestDueSeconds = max(dst.OldestDueSeconds, age(now, oldest))
		}
	}
	return rows.Err()
}

func age(now time.Time, at sql.NullString) int64 {
	if !at.Valid {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, at.String)
	if err != nil || t.After(now) {
		return 0
	}
	return int64(now.Sub(t) / time.Second)
}

func JobQueries() []string { return []string{pendingJobs, runningJobs} }
