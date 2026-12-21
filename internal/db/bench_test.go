package db_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

const insertUser = `INSERT INTO users (email, name, password_hash) VALUES (?, ?, 'x')`

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(p/100*float64(len(sorted)) + 0.999999999)
	return sorted[min(max(rank, 1), len(sorted))-1]
}

func isBusy(err error) bool {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return false
	}
	code := se.Code() & 0xff
	return code == sqlite3.SQLITE_BUSY || code == sqlite3.SQLITE_LOCKED
}

func benchDB(b *testing.B) (*sql.DB, string) {
	b.Helper()
	path := filepath.Join(b.TempDir(), db.FileName)
	sqlDB, err := db.Open(context.Background(), path)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(context.Background(), sqlDB); err != nil {
		b.Fatal(err)
	}
	return sqlDB, path
}

type contention struct {
	latencies []time.Duration
	busy      int
	err       error
}

func writeOnce(ctx context.Context, sqlDB *sql.DB, email string) error {
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, insertUser, email, "bench"); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func runWriters(ctx context.Context, sqlDB *sql.DB, writers, perWriter int, seq *atomic.Int64) []contention {
	results := make([]contention, writers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := &results[w]
			r.latencies = make([]time.Duration, 0, perWriter)
			<-start
			for range perWriter {
				email := fmt.Sprintf("bench%d@example.com", seq.Add(1))
				began := time.Now()
				err := writeOnce(ctx, sqlDB, email)
				switch {
				case err == nil:
					r.latencies = append(r.latencies, time.Since(began))
				case isBusy(err):
					r.busy++
				default:
					r.err = err
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	return results
}

func BenchmarkWriteContention(b *testing.B) {
	const opsPerRound = 512
	for _, writers := range []int{1, 8, 32, 128} {
		b.Run(fmt.Sprintf("writers=%d", writers), func(b *testing.B) {
			sqlDB, _ := benchDB(b)
			var seq atomic.Int64
			var all []time.Duration
			var busy int
			for b.Loop() {
				for _, r := range runWriters(b.Context(), sqlDB, writers, opsPerRound/writers, &seq) {
					if r.err != nil {
						b.Fatal(r.err)
					}
					all = append(all, r.latencies...)
					busy += r.busy
				}
			}
			slices.Sort(all)
			b.ReportMetric(float64(len(all))/b.Elapsed().Seconds(), "ops/s")
			b.ReportMetric(float64(percentile(all, 50).Microseconds())/1000, "p50-ms")
			b.ReportMetric(float64(percentile(all, 99).Microseconds())/1000, "p99-ms")
			b.ReportMetric(float64(busy), "busy")
		})
	}
}

func walSize(path string) int64 {
	info, err := os.Stat(path + "-wal")
	if err != nil {
		return 0
	}
	return info.Size()
}

func checkpoint(ctx context.Context, b *testing.B, sqlDB *sql.DB, mode string) (busy, logFrames, movedFrames int64) {
	b.Helper()
	if err := sqlDB.QueryRowContext(ctx, `PRAGMA wal_checkpoint(`+mode+`)`).Scan(&busy, &logFrames, &movedFrames); err != nil {
		b.Fatal(err)
	}
	return busy, logFrames, movedFrames
}

func BenchmarkWALWithLongReader(b *testing.B) {
	const writers, perWriter = 4, 500
	for _, held := range []bool{false, true} {
		name := "reader=none"
		if held {
			name = "reader=held"
		}
		b.Run(name, func(b *testing.B) {
			var seq atomic.Int64
			var ops int
			var duringKiB, logFrames, movedFrames, afterKiB float64
			for b.Loop() {
				b.StopTimer()
				sqlDB, path := benchDB(b)
				var reader *sql.Conn
				if held {
					conn, err := sqlDB.Conn(b.Context())
					if err != nil {
						b.Fatal(err)
					}
					reader = conn
					if _, err := reader.ExecContext(b.Context(), `BEGIN`); err != nil {
						b.Fatal(err)
					}
					var n int
					if err := reader.QueryRowContext(b.Context(), `SELECT count(*) FROM users`).Scan(&n); err != nil {
						b.Fatal(err)
					}
				}
				b.StartTimer()
				for _, r := range runWriters(b.Context(), sqlDB, writers, perWriter, &seq) {
					if r.err != nil {
						b.Fatal(r.err)
					}
					ops += len(r.latencies)
				}
				b.StopTimer()
				duringKiB += float64(walSize(path)) / 1024
				_, logged, moved := checkpoint(b.Context(), b, sqlDB, "PASSIVE")
				logFrames += float64(logged)
				movedFrames += float64(moved)
				if reader != nil {
					if _, err := reader.ExecContext(b.Context(), `ROLLBACK`); err != nil {
						b.Fatal(err)
					}
					if err := reader.Close(); err != nil {
						b.Fatal(err)
					}
				}
				checkpoint(b.Context(), b, sqlDB, "TRUNCATE")
				afterKiB += float64(walSize(path)) / 1024
				b.StartTimer()
			}
			rounds := float64(b.N)
			b.ReportMetric(float64(ops)/b.Elapsed().Seconds(), "ops/s")
			b.ReportMetric(duringKiB/rounds, "wal-KiB")
			b.ReportMetric(logFrames/rounds, "wal-frames")
			b.ReportMetric(movedFrames/rounds, "checkpointed-frames")
			b.ReportMetric(afterKiB/rounds, "wal-KiB-after")
		})
	}
}

func seededImage(b *testing.B, rows int) []byte {
	b.Helper()
	ctx := context.Background()
	dir := b.TempDir()
	sqlDB, err := db.Open(ctx, filepath.Join(dir, db.FileName))
	if err != nil {
		b.Fatal(err)
	}
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		b.Fatal(err)
	}
	if rows > 0 {
		if _, err := sqlDB.ExecContext(ctx, `
			WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM c WHERE i < ?)
			INSERT INTO users (email, name, password_hash)
			SELECT 'seed' || i || '@example.com', 'seed ' || i, 'x' FROM c`, rows); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := sqlDB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		b.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		b.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		b.Fatal(err)
	}
	defer root.Close()
	image, err := root.ReadFile(db.FileName)
	if err != nil {
		b.Fatal(err)
	}
	return image
}

func openAndMigrate(ctx context.Context, b *testing.B, path string) {
	b.Helper()
	sqlDB, err := db.Open(ctx, path)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := db.Migrate(ctx, sqlDB); err != nil {
		b.Fatal(err)
	}
	b.StopTimer()
	if err := sqlDB.Close(); err != nil {
		b.Fatal(err)
	}
	b.StartTimer()
}

func BenchmarkOpenAndMigrate(b *testing.B) {
	b.Run("fresh", func(b *testing.B) {
		for b.Loop() {
			b.StopTimer()
			path := filepath.Join(b.TempDir(), db.FileName)
			b.StartTimer()
			openAndMigrate(b.Context(), b, path)
		}
	})
	for _, rows := range []int{1_000, 100_000} {
		b.Run(fmt.Sprintf("rows=%d", rows), func(b *testing.B) {
			image := seededImage(b, rows)
			for b.Loop() {
				b.StopTimer()
				dir := b.TempDir()
				root, err := os.OpenRoot(dir)
				if err != nil {
					b.Fatal(err)
				}
				err = root.WriteFile(db.FileName, image, 0o600)
				_ = root.Close()
				if err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
				openAndMigrate(b.Context(), b, filepath.Join(dir, db.FileName))
			}
			b.ReportMetric(float64(len(image))/(1<<20), "db-MiB")
		})
	}
}
