package loadgauges

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/loadstats"
)

var now = time.Date(2030, 1, 2, 9, 0, 0, 0, time.UTC)

func at(d time.Duration) string { return now.Add(d).Format(timeLayout) }

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	if _, err := sqlDB.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	return sqlDB
}

func job(t *testing.T, sqlDB *sql.DB, kind, state string, run, retry, lease any) {
	t.Helper()
	_, err := sqlDB.Exec(`INSERT INTO scheduled_jobs (kind, user_id, workspace_id, dedupe_key, run_at, retry_at, state, lease_until, created_at, updated_at)
		VALUES (?, 1, 1, lower(hex(randomblob(8))), ?, ?, ?, ?, ?, ?)`, kind, run, retry, state, lease, at(0), at(0))
	if err != nil {
		t.Fatal(err)
	}
}

func event(t *testing.T, sqlDB *sql.DB, table, state string, next, lease any) {
	t.Helper()
	var err error
	switch table {
	case "app_effects":
		_, err = sqlDB.Exec(`INSERT INTO app_effects (app_id, operation_id, position, kind, record_id, record_revision, action_kind, payload, state, next_attempt_at, lease_until)
			VALUES (1, abs(random()), 0, 'create_card', 1, 1, 'insert', '{}', ?, ?, ?)`, state, next, lease)
	case "integration_events":
		_, err = sqlDB.Exec(`INSERT INTO integration_events (integration_id, provider_event_id, source, kind, amount_minor, currency, body_sha256, occurred_at, state, next_attempt_at, lease_until)
			VALUES (1, lower(hex(randomblob(8))), 'webhook', 'payment.succeeded', 1, 'EUR', ?, ?, ?, ?, ?)`, strings.Repeat("a", 64), at(0), state, next, lease)
	default:
		_, err = sqlDB.Exec(`INSERT INTO integration_messages (integration_id, provider_message_id, source, channel, thread_key, occurred_at, state, next_attempt_at, lease_until)
			VALUES (1, lower(hex(randomblob(8))), 'webhook', 'email', 't', ?, ?, ?, ?)`, at(0), state, next, lease)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestQueuesCountPendingRunningAndOverdueByKindAndTheOldestDue(t *testing.T) {
	sqlDB := openDB(t)
	job(t, sqlDB, "alpha", "pending", at(-10*time.Minute), nil, nil)
	job(t, sqlDB, "alpha", "pending", at(-time.Hour), at(-5*time.Minute), nil)
	job(t, sqlDB, "alpha", "pending", at(time.Hour), nil, nil)
	job(t, sqlDB, "alpha", "running", at(-time.Hour), nil, at(-2*time.Minute))
	job(t, sqlDB, "beta", "pending", at(time.Hour), nil, nil)
	job(t, sqlDB, "beta", "running", at(-time.Hour), nil, at(time.Minute))
	job(t, sqlDB, "beta", "done", at(-time.Hour), nil, nil)
	job(t, sqlDB, "removed", "pending", at(-time.Hour), nil, nil)
	event(t, sqlDB, "integration_events", "pending", at(-30*time.Second), nil)
	event(t, sqlDB, "integration_events", "pending", at(time.Minute), nil)
	event(t, sqlDB, "integration_events", "running", at(-time.Hour), at(-90*time.Second))
	event(t, sqlDB, "integration_events", "applied", at(-time.Hour), nil)
	event(t, sqlDB, "app_effects", "pending", at(-10*time.Second), nil)
	event(t, sqlDB, "app_effects", "running", at(-time.Hour), at(time.Minute))
	event(t, sqlDB, "app_effects", "done", at(-time.Hour), nil)

	got, err := Queues(sqlDB, func() []string { return []string{"beta", "alpha", "idle"} })(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][4]int64{"alpha": {3, 1, 3, 600}, "beta": {1, 1, 0, 0}, "idle": {0, 0, 0, 0}}
	if len(got.Jobs) != len(want) {
		t.Fatalf("jobs = %+v", got.Jobs)
	}
	for i, j := range got.Jobs {
		if i > 0 && got.Jobs[i-1].Kind > j.Kind {
			t.Errorf("jobs are not sorted: %+v", got.Jobs)
		}
		if w := want[j.Kind]; [4]int64{j.Pending, j.Running, j.Overdue, j.OldestDueSeconds} != w {
			t.Errorf("%s = %+v, want %v", j.Kind, j, w)
		}
	}
	if got.JobsTruncated {
		t.Error("a short queue was marked truncated")
	}
	if e := got.IntegrationEvents; e.Pending != 2 || e.Running != 1 || e.Overdue != 2 || e.OldestDueSeconds != 90 {
		t.Errorf("integration events = %+v", e)
	}
	if e := got.AppEffects; e.Pending != 1 || e.Running != 1 || e.Overdue != 1 || e.OldestDueSeconds != 10 {
		t.Errorf("app effects = %+v", e)
	}
	if m := got.IntegrationMessages; m.Pending != 0 || m.Running != 0 || m.Overdue != 0 || m.OldestDueSeconds != 0 {
		t.Errorf("integration messages = %+v", m)
	}
}

func TestAQueueLongerThanTheScanLimitIsMarkedTruncated(t *testing.T) {
	sqlDB := openDB(t)
	_, err := sqlDB.Exec(fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d)
		INSERT INTO scheduled_jobs (kind, user_id, workspace_id, dedupe_key, run_at, state, created_at, updated_at)
		SELECT 'alpha', 1, 1, 'k' || i, ?, 'pending', ?, ?  FROM n`, JobScanLimit+50), at(time.Hour), at(0), at(0))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Queues(sqlDB, func() []string { return []string{"alpha"} })(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if !got.JobsTruncated || got.Jobs[0].Pending != JobScanLimit+1 {
		t.Fatalf("truncated %v, pending %d", got.JobsTruncated, got.Jobs[0].Pending)
	}
}

func TestEveryQueueReadIsBoundedByALimitAndUsesAnIndex(t *testing.T) {
	sqlDB := openDB(t)
	queries := JobQueries()[:1]
	for _, table := range []string{"app_effects", "integration_events", "integration_messages"} {
		queries = append(queries, QueueQueries(table)...)
	}
	for _, q := range queries {
		if !strings.Contains(q, "LIMIT") {
			t.Errorf("a read with no limit:\n%s", q)
		}
		rows, err := sqlDB.Query("EXPLAIN QUERY PLAN "+q, at(0), JobScanLimit+1)
		if err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			t.Log(detail)
			scan := strings.HasPrefix(detail, "SCAN") && !strings.Contains(detail, "(subquery")
			if scan && !strings.Contains(detail, "INDEX") {
				t.Errorf("a table scan: %s\n%s", detail, q)
			}
			if strings.Contains(detail, "ORDER BY") {
				t.Errorf("a sort of the whole queue: %s\n%s", detail, q)
			}
		}
		_ = rows.Close()
	}
	for _, q := range JobQueries()[1:] {
		rows, err := sqlDB.Query("EXPLAIN QUERY PLAN "+q, at(0))
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(detail, "SCAN") && !strings.Contains(detail, "INDEX") {
				t.Errorf("a table scan of the running jobs: %s", detail)
			}
		}
		_ = rows.Close()
	}
}

func TestAnOutboxLongerThanTheScanLimitIsMarkedTruncated(t *testing.T) {
	sqlDB := openDB(t)
	_, err := sqlDB.Exec(fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d)
		INSERT INTO integration_messages (integration_id, provider_message_id, source, channel, thread_key, occurred_at, state, next_attempt_at)
		SELECT 1, 'm' || i, 'webhook', 'email', 't', ?, 'pending', ? FROM n`, QueueScanLimit+20), at(0), at(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Queues(sqlDB, func() []string { return nil })(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	m := got.IntegrationMessages
	if !m.Truncated || m.Pending != QueueScanLimit+1 || got.IntegrationEvents.Truncated || got.AppEffects.Truncated {
		t.Fatalf("%+v %+v %+v", m, got.IntegrationEvents, got.AppEffects)
	}
}

func effects(t *testing.T, sqlDB *sql.DB, state string, count int, next, lease any) {
	t.Helper()
	_, err := sqlDB.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO app_effects (app_id, operation_id, position, kind, record_id, record_revision, action_kind, payload, state, next_attempt_at, lease_until)
		SELECT 1, coalesce((SELECT max(operation_id) FROM app_effects), 0) + i, 0, 'create_card', 1, 1, 'insert', '{}', ?, ?, ? FROM n`,
		count, state, next, lease)
	if err != nil {
		t.Fatal(err)
	}
}

func TestEachStateOfTheAppsOutboxIsReadUpToTheScanLimitOnItsOwn(t *testing.T) {
	const over = QueueScanLimit + 20
	for _, tc := range []struct {
		name             string
		pending, running int
		want             loadstats.Queue
	}{
		{"both states under the limit and over it together", 6000, 6000,
			loadstats.Queue{Pending: 6000, Running: 6000, Overdue: 12000, OldestDueSeconds: 120}},
		{"both states at the limit", QueueScanLimit, QueueScanLimit,
			loadstats.Queue{Pending: QueueScanLimit, Running: QueueScanLimit, Overdue: 2 * QueueScanLimit, OldestDueSeconds: 120}},
		{"pending over the limit", over, 30,
			loadstats.Queue{Pending: QueueScanLimit + 1, Running: 30, Overdue: QueueScanLimit + 31, OldestDueSeconds: 120, Truncated: true}},
		{"running over the limit", 30, over,
			loadstats.Queue{Pending: 30, Running: QueueScanLimit + 1, Overdue: QueueScanLimit + 31, OldestDueSeconds: 120, Truncated: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sqlDB := openDB(t)
			effects(t, sqlDB, "pending", tc.pending, at(-time.Minute), nil)
			effects(t, sqlDB, "running", tc.running, at(-time.Hour), at(-2*time.Minute))
			got, err := Queues(sqlDB, func() []string { return nil })(context.Background(), now)
			if err != nil {
				t.Fatal(err)
			}
			if got.AppEffects != tc.want {
				t.Errorf("app effects = %+v, want %+v", got.AppEffects, tc.want)
			}
		})
	}
}

func TestATimestampThatCannotBeReadMakesTheQueuesAnErrorNotZeroes(t *testing.T) {
	sqlDB := openDB(t)
	if _, err := sqlDB.Exec(`PRAGMA ignore_check_constraints = ON`); err != nil {
		t.Fatal(err)
	}
	event(t, sqlDB, "integration_events", "pending", "00000000000000000000000000", nil)
	if _, err := Queues(sqlDB, func() []string { return nil })(context.Background(), now); err == nil {
		t.Fatal("an unreadable timestamp was answered as a figure")
	}
}

func TestAFailingQueueReadIsAnErrorNotZeroes(t *testing.T) {
	sqlDB := openDB(t)
	if _, err := sqlDB.Exec(`DROP TABLE integration_messages`); err != nil {
		t.Fatal(err)
	}
	if _, err := Queues(sqlDB, func() []string { return nil })(context.Background(), now); err == nil {
		t.Fatal("a missing table answered")
	}
}
