package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func openShortBusy(t *testing.T, onBusy func()) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), FileName)
	d, err := dsn(path)
	if err != nil {
		t.Fatal(err)
	}
	d = strings.Replace(d, "_busy_timeout=5000", "_busy_timeout=1", 1)
	sqlDB, err := openCounted(context.Background(), path, d, onBusy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := sqlDB.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	return sqlDB
}

func TestABusyReturnIsCountedOncePerRefusal(t *testing.T) {
	var busy atomic.Int64
	sqlDB := openShortBusy(t, func() { busy.Add(1) })
	holder, err := sqlDB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	if busy.Load() != 0 {
		t.Fatalf("counted %d before any refusal", busy.Load())
	}
	if _, err := sqlDB.BeginTx(context.Background(), nil); err == nil {
		t.Fatal("a second writer was not refused")
	}
	if got := busy.Load(); got != 1 {
		t.Fatalf("a refused begin counted %d times", got)
	}
	if _, err := sqlDB.Exec(`INSERT INTO t (v) VALUES ('x')`); err == nil {
		t.Fatal("a write beside the open writer was not refused")
	}
	if got := busy.Load(); got != 2 {
		t.Fatalf("a refused write counted %d in all", got)
	}
}

func TestErrorsThatAreNotBusyAreNotCounted(t *testing.T) {
	var busy atomic.Int64
	sqlDB := openShortBusy(t, func() { busy.Add(1) })
	if _, err := sqlDB.Exec(`INSERT INTO t (v) VALUES (NULL)`); err == nil {
		t.Fatal("a constraint was not enforced")
	}
	if _, err := sqlDB.Exec(`NOT SQL`); err == nil {
		t.Fatal("bad SQL was accepted")
	}
	if _, err := sqlDB.Query(`SELECT * FROM missing`); err == nil {
		t.Fatal("a missing table was found")
	}
	if got := busy.Load(); got != 0 {
		t.Fatalf("counted %d errors that are not busy", got)
	}
}

func benchWrites(b *testing.B, sqlDB *sql.DB) {
	b.Helper()
	if _, err := sqlDB.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT NOT NULL)`); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tx, err := sqlDB.Begin()
		if err != nil {
			b.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO t (v) VALUES (?)`, "x"); err != nil {
			b.Fatal(err)
		}
		var v string
		if err := tx.QueryRow(`SELECT v FROM t WHERE id = ?`, i+1).Scan(&v); err != nil {
			b.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTransactionPlain(b *testing.B) {
	sqlDB, err := Open(context.Background(), filepath.Join(b.TempDir(), FileName))
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()
	benchWrites(b, sqlDB)
}

func BenchmarkTransactionCounted(b *testing.B) {
	sqlDB, err := OpenCounted(context.Background(), filepath.Join(b.TempDir(), FileName), func() {})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()
	benchWrites(b, sqlDB)
}
