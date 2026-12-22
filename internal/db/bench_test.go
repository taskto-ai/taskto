package db_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

const insertUser = `INSERT INTO users (email, name, password_hash) VALUES (?, ?, 'x')`

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p * float64(len(sorted)) / 100))
	return sorted[min(max(rank, 1), len(sorted))-1]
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

func warmPool(ctx context.Context, b *testing.B, sqlDB *sql.DB, size int) {
	b.Helper()
	sqlDB.SetMaxIdleConns(size)
	sqlDB.SetMaxOpenConns(size)
	conns := make([]*sql.Conn, 0, size)
	for range size {
		var conn *sql.Conn
		var err error
		dbtest.Apart(func() { conn, err = sqlDB.Conn(ctx) })
		if err != nil {
			b.Fatal(err)
		}
		conns = append(conns, conn)
	}
	for _, conn := range conns {
		if err := conn.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

type contention struct {
	latencies []time.Duration
	busy      int
	err       error
}

type benchWrite func(ctx context.Context, tx *sql.Tx, n int64) error

func oneUser(ctx context.Context, tx *sql.Tx, n int64) error {
	_, err := tx.ExecContext(ctx, insertUser, fmt.Sprintf("bench%d@example.com", n), "bench")
	return err
}

func threeNotes(ctx context.Context, tx *sql.Tx, n int64) error {
	for range 3 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO bench_notes (user_id, body) VALUES (1, ?)`, n); err != nil {
			return err
		}
	}
	return nil
}

func addNotesTable(b *testing.B, sqlDB *sql.DB) {
	b.Helper()
	if _, err := sqlDB.Exec(`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'notes@example.com', 'notes', 'x');
		CREATE TABLE bench_notes (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id), body TEXT NOT NULL);
		CREATE INDEX bench_notes_user ON bench_notes (user_id)`); err != nil {
		b.Fatal(err)
	}
}

func writeOnce(ctx context.Context, sqlDB *sql.DB, write benchWrite, n int64) error {
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := write(ctx, tx, n); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func runWriters(ctx context.Context, sqlDB *sql.DB, writers, perWriter int, write benchWrite, seq *atomic.Int64) []contention {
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
				n := seq.Add(1)
				began := time.Now()
				err := writeOnce(ctx, sqlDB, write, n)
				switch {
				case err == nil:
					r.latencies = append(r.latencies, time.Since(began))
				case db.IsBusy(err):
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

func BenchmarkWriteContention(b *testing.B) { benchContention(b, oneUser) }

func BenchmarkOrdinaryWriteContention(b *testing.B) { benchContention(b, threeNotes) }

func benchContention(b *testing.B, write benchWrite) {
	const opsPerRound = 512
	for _, writers := range []int{1, 8, 32, 128} {
		b.Run(fmt.Sprintf("writers=%d", writers), func(b *testing.B) {
			sqlDB, _ := benchDB(b)
			addNotesTable(b, sqlDB)
			warmPool(b.Context(), b, sqlDB, writers)
			var seq atomic.Int64
			var all []time.Duration
			var busy int
			for b.Loop() {
				for _, r := range runWriters(b.Context(), sqlDB, writers, opsPerRound/writers, write, &seq) {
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
			b.ReportMetric(float64(busy)/float64(b.N), "busy/round")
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
	var err error
	dbtest.Apart(func() {
		err = sqlDB.QueryRowContext(ctx, `PRAGMA wal_checkpoint(`+mode+`)`).Scan(&busy, &logFrames, &movedFrames)
	})
	if err != nil {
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
				var reader *sql.Tx
				if held {
					tx, err := sqlDB.BeginTx(b.Context(), &sql.TxOptions{ReadOnly: true})
					if err != nil {
						b.Fatal(err)
					}
					reader = tx
					var n int
					if err := reader.QueryRowContext(b.Context(), `SELECT count(*) FROM users`).Scan(&n); err != nil {
						b.Fatal(err)
					}
				}
				b.StartTimer()
				for _, r := range runWriters(b.Context(), sqlDB, writers, perWriter, oneUser, &seq) {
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
					if err := reader.Rollback(); err != nil {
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

func replaceFile(b *testing.B, root *os.Root, image []byte) {
	b.Helper()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := root.Remove(db.FileName + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			b.Fatal(err)
		}
	}
	if image != nil {
		if err := root.WriteFile(db.FileName, image, 0o600); err != nil {
			b.Fatal(err)
		}
	}
}

func benchRoot(b *testing.B) (*os.Root, string) {
	b.Helper()
	dir := b.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = root.Close() })
	return root, filepath.Join(dir, db.FileName)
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
		root, path := benchRoot(b)
		for b.Loop() {
			b.StopTimer()
			replaceFile(b, root, nil)
			b.StartTimer()
			openAndMigrate(b.Context(), b, path)
		}
	})
	for _, rows := range []int{1_000, 100_000} {
		b.Run(fmt.Sprintf("rows=%d", rows), func(b *testing.B) {
			image := seededImage(b, rows)
			root, path := benchRoot(b)
			for b.Loop() {
				b.StopTimer()
				replaceFile(b, root, image)
				b.StartTimer()
				openAndMigrate(b.Context(), b, path)
			}
			b.ReportMetric(float64(len(image))/(1<<20), "db-MiB")
		})
	}
}
