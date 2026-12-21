package schedule

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

const benchKind Kind = "bench.claim"

func benchSeeded(b *testing.B, jobs int) *Service {
	b.Helper()
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(b.TempDir(), db.FileName))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		b.Fatal(err)
	}
	var user, workspace int64
	if err := sqlDB.QueryRowContext(ctx, `INSERT INTO users (email, name, password_hash) VALUES ('bench@example.com', 'bench', 'x') RETURNING id`).Scan(&user); err != nil {
		b.Fatal(err)
	}
	if err := sqlDB.QueryRowContext(ctx, `INSERT INTO workspaces (name) VALUES ('Bench') RETURNING id`).Scan(&workspace); err != nil {
		b.Fatal(err)
	}
	due := stamp(time.Now().Add(-time.Minute))
	if _, err := sqlDB.ExecContext(ctx, `
		WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM c WHERE i < ?)
		INSERT INTO scheduled_jobs (kind, user_id, workspace_id, dedupe_key, run_at, created_at, updated_at)
		SELECT ?, ?, ?, 'job-' || i, ?, ?, ? FROM c`, jobs, string(benchKind), user, workspace, due, due, due); err != nil {
		b.Fatal(err)
	}
	s := New(sqlDB, access.New(sqlDB, nil), Options{})
	if err := s.RegisterServer(benchKind, func(context.Context, Job) error { return nil }); err != nil {
		b.Fatal(err)
	}
	return s
}

func drain(ctx context.Context, b *testing.B, workers int, step func(context.Context) (bool, error)) int64 {
	b.Helper()
	var done atomic.Int64
	var mu sync.Mutex
	var failures []error
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				ok, err := step(ctx)
				if err != nil {
					mu.Lock()
					failures = append(failures, err)
					mu.Unlock()
					return
				}
				if !ok {
					return
				}
				done.Add(1)
			}
		}()
	}
	wg.Wait()
	if err := errors.Join(failures...); err != nil {
		b.Fatal(err)
	}
	return done.Load()
}

func BenchmarkClaim(b *testing.B) {
	const jobs = 2000
	modes := []struct {
		name string
		step func(*Service) func(context.Context) (bool, error)
	}{
		{"claim", func(s *Service) func(context.Context) (bool, error) {
			return func(ctx context.Context) (bool, error) {
				_, found, err := s.claim(ctx)
				return found, err
			}
		}},
		{"run", func(s *Service) func(context.Context) (bool, error) { return s.runOne }},
	}
	for _, mode := range modes {
		for _, workers := range []int{1, 4} {
			b.Run(fmt.Sprintf("%s/workers=%d", mode.name, workers), func(b *testing.B) {
				var total int64
				for b.Loop() {
					b.StopTimer()
					s := benchSeeded(b, jobs)
					b.StartTimer()
					total += drain(b.Context(), b, workers, mode.step(s))
				}
				if total != int64(jobs*b.N) {
					b.Fatalf("%d jobs were taken, want %d", total, jobs*b.N)
				}
				b.ReportMetric(float64(total)/b.Elapsed().Seconds(), "jobs/s")
			})
		}
	}
}
