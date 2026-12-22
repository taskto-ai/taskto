package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"modernc.org/sqlite"
)

func openShortBusy(t *testing.T, onBusy func(), swaps ...string) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), FileName)
	d, err := dsn(path)
	if err != nil {
		t.Fatal(err)
	}
	d = strings.Replace(d, "_busy_timeout=5000", "_busy_timeout=1", 1)
	for i := 0; i+1 < len(swaps); i += 2 {
		d = strings.Replace(d, swaps[i], swaps[i+1], 1)
	}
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

func beginApart(t *testing.T, sqlDB *sql.DB) *sql.Tx {
	t.Helper()
	var tx *sql.Tx
	var err error
	aside(func() { tx, err = sqlDB.BeginTx(context.Background(), nil) })
	if err != nil {
		t.Fatal(err)
	}
	return tx
}

func beginInAnotherProcess(t *testing.T, sqlDB *sql.DB) *sql.Tx {
	t.Helper()
	var path string
	if err := sqlDB.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	other, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	return beginApart(t, other)
}

func TestABusyReturnIsCountedOncePerRefusal(t *testing.T) {
	var busy atomic.Int64
	sqlDB := openShortBusy(t, func() { busy.Add(1) })
	holder := beginApart(t, sqlDB)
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

func busyCode(t *testing.T, err error) int {
	t.Helper()
	var se *sqlite.Error
	if !errors.As(err, &se) {
		t.Fatalf("%v is not a *sqlite.Error through the counted database", err)
	}
	return se.Code() & 0xff
}

func TestTheSQLiteErrorStillMatchesWithItsBusyCodeThroughACountedDB(t *testing.T) {
	var busy atomic.Int64
	sqlDB := openShortBusy(t, func() { busy.Add(1) })
	holder := beginInAnotherProcess(t, sqlDB)
	defer func() { _ = holder.Rollback() }()
	_, beginErr := sqlDB.BeginTx(context.Background(), nil)
	if got := busyCode(t, beginErr); got != sqliteBusy {
		t.Fatalf("a refused begin has code %d", got)
	}
	_, execErr := sqlDB.Exec(`INSERT INTO t (v) VALUES ('x')`)
	if got := busyCode(t, execErr); got != sqliteBusy {
		t.Fatalf("a refused write has code %d", got)
	}
	_, queryErr := sqlDB.Query(`INSERT INTO t (v) VALUES ('x') RETURNING id`)
	if got := busyCode(t, queryErr); got != sqliteBusy {
		t.Fatalf("a refused returning write has code %d", got)
	}
	if got := busy.Load(); got != 3 {
		t.Fatalf("counted %d of 3 refusals", got)
	}
}

func TestAPreparedStatementsBusyReturnIsCounted(t *testing.T) {
	var busy atomic.Int64
	sqlDB := openShortBusy(t, func() { busy.Add(1) })
	insert, err := sqlDB.Prepare(`INSERT INTO t (v) VALUES (?)`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = insert.Close() }()
	returning, err := sqlDB.Prepare(`INSERT INTO t (v) VALUES (?) RETURNING id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = returning.Close() }()
	if _, err := insert.Exec("free"); err != nil {
		t.Fatal(err)
	}
	if busy.Load() != 0 {
		t.Fatalf("counted %d before any refusal", busy.Load())
	}
	holder := beginInAnotherProcess(t, sqlDB)
	defer func() { _ = holder.Rollback() }()
	_, execErr := insert.Exec("x")
	if got := busyCode(t, execErr); got != sqliteBusy {
		t.Fatalf("a refused prepared write has code %d", got)
	}
	if got := busy.Load(); got != 1 {
		t.Fatalf("a refused prepared exec counted %d", got)
	}
	rows, queryErr := returning.Query("y")
	if rows != nil {
		_ = rows.Close()
	}
	if got := busyCode(t, queryErr); got != sqliteBusy {
		t.Fatalf("a refused prepared query has code %d", got)
	}
	if got := busy.Load(); got != 2 {
		t.Fatalf("a refused prepared query counted %d in all", got)
	}
}

func TestACommitsBusyReturnIsCounted(t *testing.T) {
	var busy atomic.Int64
	sqlDB := openShortBusy(t, func() { busy.Add(1) }, "_journal_mode=WAL", "_journal_mode=DELETE", "_txlock=immediate", "_txlock=deferred")
	var reader *sql.Tx
	var err error
	aside(func() {
		if reader, err = sqlDB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true}); err == nil {
			var n int
			err = reader.QueryRow(`SELECT count(*) FROM t`).Scan(&n)
		}
	})
	if reader != nil {
		defer func() { _ = reader.Rollback() }()
	}
	if err != nil {
		t.Fatal(err)
	}
	writer, err := sqlDB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Exec(`INSERT INTO t (v) VALUES ('x')`); err != nil {
		t.Fatal(err)
	}
	if busy.Load() != 0 {
		t.Fatalf("counted %d before the commit", busy.Load())
	}
	commitErr := writer.Commit()
	if got := busyCode(t, commitErr); got != sqliteBusy {
		t.Fatalf("a refused commit has code %d", got)
	}
	if got := busy.Load(); got != 1 {
		t.Fatalf("a refused commit counted %d", got)
	}
}

func TestACommitThatSucceedsIsNotCounted(t *testing.T) {
	var busy atomic.Int64
	sqlDB := openShortBusy(t, func() { busy.Add(1) })
	tx, err := sqlDB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO t (v) VALUES ('x')`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if busy.Load() != 0 {
		t.Fatalf("counted %d for a commit that worked", busy.Load())
	}
}

type restorer interface {
	NewRestore(srcURI string) (*sqlite.Backup, error)
}

func TestRawAndUnwrapReachTheDriversConnection(t *testing.T) {
	sqlDB := openShortBusy(t, func() {})
	conn, err := sqlDB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	err = conn.Raw(func(driverConn any) error {
		counted, ok := driverConn.(interface{ Unwrap() driver.Conn })
		if !ok {
			t.Fatalf("%T has no Unwrap", driverConn)
		}
		if _, ok := driverConn.(restorer); ok {
			t.Fatalf("%T already is the driver's connection", driverConn)
		}
		inner := counted.Unwrap()
		for {
			next, ok := inner.(interface{ Unwrap() driver.Conn })
			if !ok {
				break
			}
			inner = next.Unwrap()
		}
		if _, ok := inner.(restorer); !ok {
			t.Fatalf("%T at the end of the Unwrap chain cannot restore", inner)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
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
