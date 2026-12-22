package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const deferredChild = `CREATE TABLE child (id INTEGER PRIMARY KEY, parent INTEGER REFERENCES t(id) DEFERRABLE INITIALLY DEFERRED)`

func queueDB(t *testing.T, wait time.Duration) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), FileName)
	sqlDB, err := OpenWithBusyWait(context.Background(), path, wait)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	for _, stmt := range []string{`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT NOT NULL)`, deferredChild} {
		if _, err := sqlDB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return sqlDB, path
}

func queueOf(t *testing.T, sqlDB *sql.DB) *writeQueue {
	t.Helper()
	conn, err := sqlDB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	return queueIn(t, conn)
}

func queueIn(t *testing.T, conn *sql.Conn) *writeQueue {
	t.Helper()
	var queue *writeQueue
	onQueued(t, conn, func(c *queuedConn) error {
		queue = c.queue
		return nil
	})
	return queue
}

func onQueued(t *testing.T, conn *sql.Conn, do func(*queuedConn) error) {
	t.Helper()
	if err := conn.Raw(func(c any) error {
		for {
			if q, ok := c.(*queuedConn); ok {
				return do(q)
			}
			c = c.(interface{ Unwrap() driver.Conn }).Unwrap()
		}
	}); err != nil {
		t.Fatal(err)
	}
}

func (q *writeQueue) state() (taken bool, waiting int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.taken, q.waiting.Len()
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
	}
}

func mustBegin(t *testing.T, ctx context.Context, sqlDB *sql.DB) *sql.Tx {
	t.Helper()
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	return tx
}

func wantErr(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s did not fail", what)
	}
}

func TestATurnToWriteIsGivenBackOnEveryPath(t *testing.T) {
	ctx := context.Background()
	const insert, returning = `INSERT INTO t (v) VALUES ('x')`, `INSERT INTO t (v) VALUES ('x'), ('y'), ('z') RETURNING id`
	other := func(t *testing.T, path string) *sql.Tx {
		t.Helper()
		apart, err := OpenWithBusyWait(ctx, path, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = apart.Close() })
		var tx *sql.Tx
		aside(func() { tx, err = apart.BeginTx(ctx, nil) })
		if err != nil {
			t.Fatal(err)
		}
		return tx
	}
	for name, path := range map[string]func(t *testing.T, sqlDB *sql.DB, file string){
		"commit":   func(t *testing.T, sqlDB *sql.DB, _ string) { _ = mustBegin(t, ctx, sqlDB).Commit() },
		"rollback": func(t *testing.T, sqlDB *sql.DB, _ string) { _ = mustBegin(t, ctx, sqlDB).Rollback() },
		"begin refused by another process": func(t *testing.T, sqlDB *sql.DB, file string) {
			holder := other(t, file)
			_, err := sqlDB.BeginTx(ctx, nil)
			if !IsBusy(err) {
				t.Fatalf("begin = %v, want busy", err)
			}
			_ = holder.Rollback()
		},
		"begin whose context ends at SQLite's lock": func(t *testing.T, sqlDB *sql.DB, file string) {
			holder := other(t, file)
			short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
			defer cancel()
			_, err := sqlDB.BeginTx(short, nil)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("begin = %v, want its context's end", err)
			}
			_ = holder.Rollback()
		},
		"write refused by another process": func(t *testing.T, sqlDB *sql.DB, file string) {
			holder := other(t, file)
			if _, err := sqlDB.Exec(insert); !IsBusy(err) {
				t.Fatalf("write = %v, want busy", err)
			}
			if err := sqlDB.QueryRow(returning).Scan(new(int)); !IsBusy(err) {
				t.Fatalf("write with rows = %v, want busy", err)
			}
			_ = holder.Rollback()
		},
		"commit that fails": func(t *testing.T, sqlDB *sql.DB, _ string) {
			tx := mustBegin(t, ctx, sqlDB)
			if _, err := tx.Exec(`INSERT INTO child (parent) VALUES (99)`); err != nil {
				t.Fatal(err)
			}
			wantErr(t, "a commit with a broken reference", tx.Commit())
		},
		"context ended inside a transaction": func(t *testing.T, sqlDB *sql.DB, _ string) {
			ending, cancel := context.WithCancel(ctx)
			mustBegin(t, ending, sqlDB)
			cancel()
		},
		"context ended inside a statement": func(t *testing.T, sqlDB *sql.DB, _ string) {
			short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
			defer cancel()
			_, err := sqlDB.ExecContext(short, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) INSERT INTO t (v) SELECT i FROM n`)
			wantErr(t, "an endless write", err)
		},
		"write": func(t *testing.T, sqlDB *sql.DB, _ string) {
			if _, err := sqlDB.Exec(insert); err != nil {
				t.Fatal(err)
			}
		},
		"write that breaks a constraint": func(t *testing.T, sqlDB *sql.DB, _ string) {
			_, err := sqlDB.Exec(`INSERT INTO t (v) VALUES (NULL)`)
			wantErr(t, "a NULL", err)
			wantErr(t, "a NULL with rows", sqlDB.QueryRow(`INSERT INTO t (v) VALUES (NULL) RETURNING id`).Scan(new(int)))
		},
		"write that isn't SQL": func(t *testing.T, sqlDB *sql.DB, _ string) {
			_, err := sqlDB.Exec(`INSERT NONSENSE`)
			wantErr(t, "nonsense", err)
			_, err = sqlDB.Prepare(`INSERT NONSENSE`)
			wantErr(t, "prepared nonsense", err)
		},
		"rows of a write read to their end": func(t *testing.T, sqlDB *sql.DB, _ string) {
			rows, err := sqlDB.Query(returning)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
		},
		"rows of a write closed early": func(t *testing.T, sqlDB *sql.DB, _ string) {
			if err := sqlDB.QueryRow(returning).Scan(new(int)); err != nil {
				t.Fatal(err)
			}
		},
		"rows of a write whose context ends": func(t *testing.T, sqlDB *sql.DB, _ string) {
			ending, cancel := context.WithCancel(ctx)
			rows, err := sqlDB.QueryContext(ending, returning)
			if err != nil {
				t.Fatal(err)
			}
			rows.Next()
			cancel()
		},
		"prepared writes": func(t *testing.T, sqlDB *sql.DB, _ string) {
			for _, query := range []string{insert, returning} {
				stmt, err := sqlDB.Prepare(query)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := stmt.Exec(); err != nil {
					t.Fatal(err)
				}
				rows, err := stmt.Query()
				if err != nil {
					t.Fatal(err)
				}
				_ = rows.Close()
				_ = stmt.Close()
			}
		},
		"two writes on one connection, one inside the other's rows": func(t *testing.T, sqlDB *sql.DB, _ string) {
			conn, err := sqlDB.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := conn.QueryContext(ctx, returning)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.ExecContext(ctx, insert); err != nil {
				t.Fatal(err)
			}
			_ = rows.Close()
			_ = conn.Close()
		},
		"two writes whose rows overlap": func(t *testing.T, sqlDB *sql.DB, _ string) {
			conn, err := sqlDB.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			queue := queueIn(t, conn)
			var open [2]*sql.Rows
			for i := range open {
				if open[i], err = conn.QueryContext(ctx, returning); err != nil {
					t.Fatal(err)
				}
				defer func() { _ = open[i].Close() }()
			}
			_ = open[0].Close()
			if taken, _ := queue.state(); !taken {
				t.Fatal("the turn ended with the first rows, before the last")
			}
			_ = open[1].Close()
			if taken, _ := queue.state(); taken {
				t.Fatal("the turn outlived the last rows")
			}
		},
		"a write inside a transaction, its rows closed": func(t *testing.T, sqlDB *sql.DB, _ string) {
			queue := queueOf(t, sqlDB)
			tx := mustBegin(t, ctx, sqlDB)
			if err := tx.QueryRow(returning).Scan(new(int)); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(insert); err != nil {
				t.Fatal(err)
			}
			if taken, _ := queue.state(); !taken {
				t.Fatal("the turn ended before the transaction")
			}
			_ = tx.Commit()
		},
		"a connection closed inside a transaction": func(t *testing.T, sqlDB *sql.DB, _ string) {
			conn := takeTurn(t, sqlDB)
			_ = discard(conn)
		},
	} {
		t.Run(name, func(t *testing.T) {
			sqlDB, file := queueDB(t, 200*time.Millisecond)
			queue := queueOf(t, sqlDB)
			path(t, sqlDB, file)
			eventually(t, "the turn was never given back", func() bool { taken, _ := queue.state(); return !taken })
			if _, err := sqlDB.Exec(insert); err != nil {
				t.Fatalf("the next write: %v", err)
			}
			var ms int
			if err := sqlDB.QueryRow(`PRAGMA busy_timeout`).Scan(&ms); err != nil || ms != 200 {
				t.Fatalf("SQLite's own wait is %d ms, %v; want the 200 it was opened with", ms, err)
			}
		})
	}
}

func TestATurnIsGivenBackWhenTheHookOfACommitFails(t *testing.T) {
	refuse := atomic.Bool{}
	sqlDB, err := OpenServer(context.Background(), filepath.Join(t.TempDir(), FileName), nil, func(context.Context, TxConn) error {
		if refuse.Load() {
			return errors.New("refused")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()
	queue := queueOf(t, sqlDB)
	refuse.Store(true)
	wantErr(t, "a commit its hook refuses", mustBegin(t, context.Background(), sqlDB).Commit())
	if taken, _ := queue.state(); taken {
		t.Fatal("the turn was not given back")
	}
}

func takeTurn(t *testing.T, sqlDB *sql.DB) *sql.Conn {
	t.Helper()
	conn, err := sqlDB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	onQueued(t, conn, func(c *queuedConn) error { return c.enter(context.Background()) })
	return conn
}

func TestATurnLeftBehindEndsWithTheNextUseOfItsConnectionOrItsClose(t *testing.T) {
	for name, use := range map[string]func(*queuedConn) error{
		"the next use": func(c *queuedConn) error { return c.ResetSession(context.Background()) },
		"the close":    (*queuedConn).Close,
	} {
		conn := &queuedConn{Conn: &fakeConn{}, queue: &writeQueue{}, wait: time.Second}
		if err := conn.enter(context.Background()); err != nil {
			t.Fatal(err)
		}
		conn.inTx, conn.readOnly = true, true
		if !conn.IsValid() {
			t.Fatal("a connection that holds a turn is not valid")
		}
		if taken, _ := conn.queue.state(); !taken || conn.uses != 1 || !conn.inTx {
			t.Fatal("asking whether a connection is valid changed it")
		}
		if err := use(conn); err != nil {
			t.Fatal(err)
		}
		if taken, _ := conn.queue.state(); taken {
			t.Fatalf("%s of a connection left its turn taken", name)
		}
	}
}

func TestTheNextUseOfAConnectionStartsAfresh(t *testing.T) {
	inner := &fakeConn{}
	conn := &queuedConn{Conn: inner, queue: &writeQueue{}, wait: time.Second, uses: 1, inTx: true, readOnly: true, shortened: true}
	if err := conn.ResetSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if conn.inTx || conn.readOnly || conn.shortened {
		t.Fatalf("left behind: in a transaction %v, read-only %v, a shortened wait %v", conn.inTx, conn.readOnly, conn.shortened)
	}
	if want := []string{"PRAGMA busy_timeout = 1000"}; !slices.Equal(inner.execs, want) {
		t.Fatalf("ran %q, want %q", inner.execs, want)
	}
}

func TestATurnWhoseWaitCannotBeShortenedIsGivenBack(t *testing.T) {
	q := &writeQueue{}
	if _, err := q.take(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	conn := &queuedConn{Conn: &fakeConn{execErr: errors.New("no")}, queue: q, wait: 10 * time.Second}
	entered := make(chan error, 1)
	go func() { entered <- conn.enter(context.Background()) }()
	eventually(t, "the write never waited", func() bool { _, waiting := q.state(); return waiting == 1 })
	time.Sleep(conn.wait/50 + 10*time.Millisecond)
	q.give()
	wantErr(t, "a wait that can't be shortened", <-entered)
	if taken, _ := q.state(); taken {
		t.Fatal("the turn is still taken")
	}
}

func TestATurnHandedOnIsStillTaken(t *testing.T) {
	q := &writeQueue{}
	if _, err := q.take(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() { _, err := q.take(context.Background(), 10*time.Second); second <- err }()
	eventually(t, "the second never waited", func() bool { _, waiting := q.state(); return waiting == 1 })
	q.give()
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if _, err := q.take(context.Background(), 20*time.Millisecond); !errors.Is(err, errWriteQueue) {
		t.Fatalf("a third writer took the turn the second still holds: %v", err)
	}
}

type turnSpy struct {
	fakeConn
	queue *writeQueue
	held  []bool
}

func (c *turnSpy) look()           { taken, _ := c.queue.state(); c.held = append(c.held, taken) }
func (c *turnSpy) Commit() error   { c.look(); return nil }
func (c *turnSpy) Rollback() error { c.look(); return nil }
func (c *turnSpy) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	c.look()
	return c, nil
}

func TestATransactionHoldsItsTurnUntilItsEndHasRun(t *testing.T) {
	for name, end := range map[string]func(driver.Tx) error{"commit": driver.Tx.Commit, "rollback": driver.Tx.Rollback} {
		q := &writeQueue{}
		inner := &turnSpy{queue: q}
		tx, err := (&queuedConn{Conn: inner, queue: q, wait: time.Second}).BeginTx(context.Background(), driver.TxOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if err := end(tx); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(inner.held, []bool{true, true}) {
			t.Fatalf("the turn was held at the begin and at the %s: %v", name, inner.held)
		}
	}
}

func TestAConnectionWhoseWaitCannotBeRestoredIsNotUsedAgain(t *testing.T) {
	conn := &queuedConn{Conn: &fakeConn{execErr: errors.New("no")}, queue: &writeQueue{}, wait: time.Second, uses: 1, shortened: true}
	conn.leave()
	if conn.IsValid() {
		t.Fatal("it is still valid")
	}
}

type fakeConn struct {
	panics  bool
	execErr error
	execs   []string
}

func (c *fakeConn) call() {
	if c.panics {
		panic("inside the driver")
	}
}

func (c *fakeConn) Prepare(string) (driver.Stmt, error) { return nil, nil }
func (c *fakeConn) Begin() (driver.Tx, error)           { return nil, nil }
func (c *fakeConn) Close() error                        { return nil }
func (c *fakeConn) IsValid() bool                       { return true }
func (c *fakeConn) ResetSession(context.Context) error  { return nil }
func (c *fakeConn) Commit() error                       { c.call(); return nil }
func (c *fakeConn) Rollback() error                     { c.call(); return nil }
func (c *fakeConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	c.call()
	return c, nil
}
func (c *fakeConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.call()
	c.execs = append(c.execs, query)
	return driver.ResultNoRows, c.execErr
}

func (c *fakeConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	c.call()
	return nil, nil
}

func TestAPanicGivesTheTurnBack(t *testing.T) {
	ctx := context.Background()
	begun := func(c *queuedConn, inner *fakeConn) driver.Tx {
		tx, err := c.BeginTx(ctx, driver.TxOptions{})
		if err != nil {
			t.Fatal(err)
		}
		inner.panics = true
		return tx
	}
	for name, use := range map[string]func(*queuedConn, *fakeConn){
		"begin": func(c *queuedConn, inner *fakeConn) { inner.panics = true; _, _ = c.BeginTx(ctx, driver.TxOptions{}) },
		"exec": func(c *queuedConn, inner *fakeConn) {
			inner.panics = true
			_, _ = c.ExecContext(ctx, `DELETE FROM t`, nil)
		},
		"query": func(c *queuedConn, inner *fakeConn) {
			inner.panics = true
			_, _ = c.QueryContext(ctx, `DELETE FROM t`, nil)
		},
		"commit":   func(c *queuedConn, inner *fakeConn) { _ = begun(c, inner).Commit() },
		"rollback": func(c *queuedConn, inner *fakeConn) { _ = begun(c, inner).Rollback() },
	} {
		inner := &fakeConn{}
		conn := &queuedConn{Conn: inner, queue: &writeQueue{}, wait: time.Second}
		func() {
			defer func() {
				if recover() == nil {
					t.Fatalf("%s did not panic", name)
				}
			}()
			use(conn, inner)
		}()
		if taken, _ := conn.queue.state(); taken || conn.uses != 0 {
			t.Fatalf("a panic in %s kept the turn", name)
		}
	}
}

func TestAPanicInTheHookOfACommitEndsItsTransaction(t *testing.T) {
	panics := atomic.Bool{}
	sqlDB, err := OpenServer(context.Background(), filepath.Join(t.TempDir(), FileName), nil, func(context.Context, TxConn) error {
		if panics.Load() {
			panic("inside the hook")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()
	if _, err := sqlDB.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	panics.Store(true)
	aside(func() {
		defer func() { _ = recover() }()
		tx := mustBegin(t, context.Background(), sqlDB)
		_, _ = tx.Exec(`INSERT INTO t DEFAULT VALUES`)
		_ = tx.Commit()
	})
	panics.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO t DEFAULT VALUES`); err != nil {
		t.Fatalf("the next write: %v", err)
	}
	var rows int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM t`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("%d rows, %v; want only the later write's", rows, err)
	}
}

func TestATurnHandedOverAsItsWaiterGivesUpGoesToTheNext(t *testing.T) {
	queue := &writeQueue{}
	if _, err := queue.take(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	turn := make(chan struct{})
	place := queue.waiting.PushBack(turn)
	next := make(chan struct{})
	queue.waiting.PushBack(next)
	queue.give()
	if err := queue.leave(place, turn, context.Canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("leave = %v", err)
	}
	select {
	case <-next:
	default:
		t.Fatal("the turn was lost")
	}
	queue.give()
	if taken, waiting := queue.state(); taken || waiting != 0 {
		t.Fatalf("taken %v with %d waiting", taken, waiting)
	}
}

func TestATransactionBegunWithAStatementIsRefused(t *testing.T) {
	ctx := context.Background()
	sqlDB, _ := queueDB(t, 200*time.Millisecond)
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{`BEGIN`, `BEGIN IMMEDIATE`, `SAVEPOINT s`, `DELETE FROM t; BEGIN`} {
		if _, err := conn.ExecContext(ctx, stmt); !errors.Is(err, errTextBegin) {
			t.Fatalf("%s = %v, want it refused", stmt, err)
		}
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{`SAVEPOINT s`, `INSERT INTO t (v) VALUES ('x')`, `ROLLBACK TO s`, `RELEASE s`} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s inside a transaction: %v", stmt, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `SAVEPOINT s`); !errors.Is(err, errTextBegin) {
		t.Fatalf("a savepoint after the transaction = %v, want it refused", err)
	}
	_ = conn.Close()
}

func TestAWriteInAReadOnlyTransactionIsRefused(t *testing.T) {
	ctx := context.Background()
	sqlDB, _ := queueDB(t, 200*time.Millisecond)
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	const insert = `INSERT INTO t (v) VALUES ('x') RETURNING id`
	stmt, err := tx.PrepareContext(ctx, insert)
	if err != nil {
		t.Fatal(err)
	}
	for name, write := range map[string]func() error{
		"exec":          func() error { _, err := tx.ExecContext(ctx, insert); return err },
		"rows":          func() error { return tx.QueryRowContext(ctx, insert).Scan(new(int)) },
		"prepared":      func() error { _, err := stmt.ExecContext(ctx); return err },
		"prepared rows": func() error { return stmt.QueryRowContext(ctx).Scan(new(int)) },
	} {
		if err := write(); !errors.Is(err, errReadOnlyWrite) {
			t.Fatalf("%s = %v, want it refused", name, err)
		}
	}
	var rows int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM t`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("%d rows, %v; want none", rows, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, insert); err != nil {
		t.Fatalf("a write after the read-only transaction: %v", err)
	}
}

func TestAWriteTakenForAReadWaitsAtSQLitesOwnLock(t *testing.T) {
	const misread = `PRAGMA user_version = 7`
	if verbOf(misread) != reads {
		t.Fatalf("%s is known as a write; the test needs one that isn't", misread)
	}
	sqlDB, _ := queueDB(t, 300*time.Millisecond)
	holder := beginApart(t, sqlDB)
	if _, err := sqlDB.Exec(misread); !IsBusy(err) {
		t.Fatalf("beside a writer that stays = %v, want busy", err)
	}
	time.AfterFunc(50*time.Millisecond, func() { _ = holder.Rollback() })
	if _, err := sqlDB.Exec(misread); err != nil {
		t.Fatalf("beside a writer that ends: %v", err)
	}
}

func TestAWriteWaitsForAnotherProcessToLetGoOfTheLock(t *testing.T) {
	sqlDB, path := queueDB(t, 5*time.Second)
	apart, err := OpenWithBusyWait(context.Background(), path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = apart.Close() }()
	for name, write := range map[string]func() error{
		"begin": func() error {
			tx, err := sqlDB.BeginTx(context.Background(), nil)
			if err == nil {
				err = tx.Commit()
			}
			return err
		},
		"exec": func() error { _, err := sqlDB.Exec(`DELETE FROM t`); return err },
	} {
		holder := beginApart(t, apart)
		time.AfterFunc(100*time.Millisecond, func() { _ = holder.Rollback() })
		began := time.Now()
		if err := write(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if waited := time.Since(began); waited < 90*time.Millisecond {
			t.Fatalf("%s went through after %v, while the lock was held", name, waited)
		}
	}
}

func TestTheHookOfACommitRunsInsideTheTurnAndTheTransaction(t *testing.T) {
	var queue *writeQueue
	var inTurn bool
	sqlDB, err := OpenServer(context.Background(), filepath.Join(t.TempDir(), FileName), nil, func(_ context.Context, c TxConn) error {
		if queue == nil {
			return nil
		}
		_, waiting := queue.state()
		inTurn = waiting == 1
		_, err := c.Exec(`INSERT INTO t (v) SELECT 'hook after ' || v FROM t`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()
	if _, err := sqlDB.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	queue = queueOf(t, sqlDB)
	tx := mustBegin(t, context.Background(), sqlDB)
	if _, err := tx.Exec(`INSERT INTO t (v) VALUES ('change')`); err != nil {
		t.Fatal(err)
	}
	seen := make(chan string, 1)
	go func() {
		var rows string
		_ = sqlDB.QueryRow(`UPDATE t SET v = v RETURNING (SELECT group_concat(v) FROM t)`).Scan(&rows)
		seen <- rows
	}()
	eventually(t, "the other writer never waited", func() bool { _, waiting := queue.state(); return waiting == 1 })
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := <-seen; got != "change,hook after change" || !inTurn {
		t.Fatalf("the next writer saw %q, the hook in its turn: %v", got, inTurn)
	}
}

func TestADurableWriteThatWaitedItsTurnCommitsWithTheFullSetting(t *testing.T) {
	sqlDB, _ := queueDB(t, time.Second)
	holder := beginApart(t, sqlDB)
	time.AfterFunc(100*time.Millisecond, func() { _ = holder.Rollback() })
	during, after := 0, 0
	if err := Durable(context.Background(), sqlDB, func(ctx context.Context, conn *sql.Conn) error {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO t (v) VALUES ('x')`); err != nil {
			return err
		}
		if err := tx.QueryRow(`PRAGMA synchronous`).Scan(&during); err != nil {
			return err
		}
		return tx.Commit()
	}); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.QueryRow(`PRAGMA synchronous`).Scan(&after); err != nil || during != 2 || after != 1 {
		t.Fatalf("synchronous is %d in the write and %d after it, %v; want FULL (2) and NORMAL (1)", during, after, err)
	}
}

func TestWaitingWritersGoInTheOrderTheyCame(t *testing.T) {
	sqlDB, _ := queueDB(t, 5*time.Second)
	queue := queueOf(t, sqlDB)
	holder := beginApart(t, sqlDB)
	const writers = 12
	var mu sync.Mutex
	var order []int
	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			tx, err := sqlDB.BeginTx(context.Background(), nil)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			order = append(order, w)
			mu.Unlock()
			_ = tx.Rollback()
		})
		eventually(t, "a writer never queued", func() bool { _, waiting := queue.state(); return waiting == w+1 })
	}
	_ = holder.Rollback()
	wg.Wait()
	if !slices.IsSorted(order) || len(order) != writers {
		t.Fatalf("order = %v", order)
	}
}

func TestAWriteThatWaitsItsWholeTimeInTheQueueIsBusy(t *testing.T) {
	var counted atomic.Int64
	sqlDB := openShortBusy(t, func() { counted.Add(1) }, "_busy_timeout=1", "_busy_timeout=150")
	queue := queueOf(t, sqlDB)
	holder := beginApart(t, sqlDB)
	writes := map[string]func(ctx context.Context) error{
		"begin": func(ctx context.Context) error { _, err := sqlDB.BeginTx(ctx, nil); return err },
		"exec":  func(ctx context.Context) error { _, err := sqlDB.ExecContext(ctx, `DELETE FROM t`); return err },
		"rows": func(ctx context.Context) error {
			return sqlDB.QueryRowContext(ctx, `DELETE FROM t RETURNING id`).Scan(new(int))
		},
	}
	for name, write := range writes {
		counted.Store(0)
		ctx, mark := WithBusyMark(context.Background())
		began := time.Now()
		err := write(ctx)
		if waited := time.Since(began); !IsBusy(err) || waited < 140*time.Millisecond {
			t.Fatalf("%s = %v after %v, want busy after 150 ms", name, err, waited)
		}
		if !mark.Hit() || counted.Load() != 1 {
			t.Fatalf("%s: marked %v, counted %d; want a mark and one", name, mark.Hit(), counted.Load())
		}
		short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		short, mark = WithBusyMark(short)
		err = write(short)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || IsBusy(err) || mark.Hit() {
			t.Fatalf("%s = %v, marked %v; want its context's end", name, err, mark.Hit())
		}
	}
	if taken, waiting := queue.state(); !taken || waiting != 0 {
		t.Fatalf("taken %v with %d waiting, want only the holder", taken, waiting)
	}
	if err := sqlDB.QueryRow(`SELECT count(*) FROM t`).Scan(new(int)); err != nil {
		t.Fatalf("a read beside the writers: %v", err)
	}
	_ = holder.Rollback()
	if err := writes["exec"](context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestTheQueueAndSQLitesOwnLockShareOneBudget(t *testing.T) {
	const budget = 600 * time.Millisecond
	sqlDB, path := queueDB(t, budget)
	apart, err := OpenWithBusyWait(context.Background(), path, budget)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = apart.Close() }()
	var turn *sql.Conn
	aside(func() { turn = takeTurn(t, sqlDB) })
	defer func() { _ = turn.Close() }()
	another := beginApart(t, apart)
	defer func() { _ = another.Rollback() }()
	time.AfterFunc(budget/2, func() { onQueued(t, turn, func(c *queuedConn) error { c.leave(); return nil }) })
	conn, err := sqlDB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	began := time.Now()
	_, err = conn.BeginTx(context.Background(), nil)
	if waited := time.Since(began); !IsBusy(err) || waited < budget-50*time.Millisecond || waited > budget+budget/3 {
		t.Fatalf("begin = %v after %v in all, want busy after about %v", err, waited, budget)
	}
	var ms int64
	if err := conn.QueryRowContext(context.Background(), `PRAGMA busy_timeout`).Scan(&ms); err != nil || ms != budget.Milliseconds() {
		t.Fatalf("SQLite's own wait is %d ms after it, %v; want the %v it was opened with", ms, err, budget)
	}
}

func TestReadsNeverWaitForATurn(t *testing.T) {
	sqlDB, _ := queueDB(t, 5*time.Second)
	holder := beginApart(t, sqlDB)
	defer func() { _ = holder.Rollback() }()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, query := range []string{`SELECT count(*) FROM t`, `WITH a AS (SELECT 1 AS x) SELECT x FROM a`, `PRAGMA user_version`} {
		if err := sqlDB.QueryRowContext(ctx, query).Scan(new(int)); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	tx, err := sqlDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM t`).Scan(new(int)); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback()
}

func TestManyWritersEndingInEveryWayLeaveTheQueueFree(t *testing.T) {
	sqlDB, _ := queueDB(t, 30*time.Millisecond)
	queue := queueOf(t, sqlDB)
	var inside, most atomic.Int64
	var wg sync.WaitGroup
	for w := range uint64(24) {
		wg.Go(func() {
			dice := rand.New(rand.NewPCG(1, w))
			for range 150 {
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(dice.IntN(40000))*time.Microsecond)
				switch dice.IntN(4) {
				case 0:
					_, _ = sqlDB.ExecContext(ctx, `INSERT INTO t (v) VALUES ('x')`)
				case 1:
					_ = sqlDB.QueryRowContext(ctx, `INSERT INTO t (v) VALUES ('x'), ('y') RETURNING id`).Scan(new(int))
				case 2:
					if tx, err := sqlDB.BeginTx(ctx, nil); err == nil {
						most.Store(max(most.Load(), inside.Add(1)))
						time.Sleep(time.Duration(dice.IntN(3000)) * time.Microsecond)
						inside.Add(-1)
						_ = tx.Rollback()
					}
				case 3:
					if tx, err := sqlDB.BeginTx(ctx, nil); err == nil {
						_, _ = tx.ExecContext(ctx, `INSERT INTO t (v) VALUES ('x')`)
						_ = tx.Commit()
					}
				}
				cancel()
			}
		})
	}
	wg.Wait()
	eventually(t, "the queue stayed taken", func() bool { taken, waiting := queue.state(); return !taken && waiting == 0 })
	if most.Load() == 0 {
		t.Fatal("no transaction began")
	}
	if _, err := sqlDB.Exec(`INSERT INTO t (v) VALUES ('last')`); err != nil {
		t.Fatal(err)
	}
}
