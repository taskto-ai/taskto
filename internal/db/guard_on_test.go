//go:build dbguard

package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db/dbguard"
)

func guardedDB(t *testing.T) *sql.DB {
	t.Helper()
	sqlDB, err := Open(context.Background(), filepath.Join(t.TempDir(), "guard.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return sqlDB
}

func ping(t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	if err := sqlDB.QueryRow(`SELECT 1`).Scan(new(int)); err != nil {
		t.Fatal(err)
	}
}

func holdTheFirst(t *testing.T, sqlDB *sql.DB) *sql.Tx {
	t.Helper()
	tx, err := sqlDB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	return tx
}

func TestTheGuardLetsConnectionsThatAreNotNested(t *testing.T) {
	sqlDB := guardedDB(t)
	for range 3 {
		tx := holdTheFirst(t, sqlDB)
		var err error
		aside(func() {
			dbguard.WillConnect()
			err = sqlDB.QueryRow(`SELECT 1`).Scan(new(int))
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		dbguard.WillConnect()
		ping(t, sqlDB)
	}
}

func TestTheGuardWaitsForAConnectionThatAnotherGoroutineIsGivingBack(t *testing.T) {
	tracker := &nestingTracker{held: map[int64][]*guardConn{}}
	first, second := &guardConn{t: tracker}, &guardConn{t: tracker}
	tracker.acquire(first, callers())
	go func() {
		time.Sleep(100 * time.Millisecond)
		tracker.release(first)
	}()
	tracker.acquire(second, callers())
	tracker.release(second)
	if len(tracker.held) != 0 {
		t.Fatalf("%d goroutines still hold a connection", len(tracker.held))
	}
}

func TestTheGuardLetsAConnectionThatSomeoneElseHoldsByNow(t *testing.T) {
	tracker := &nestingTracker{held: map[int64][]*guardConn{}}
	conn := &guardConn{t: tracker}
	tracker.acquire(conn, callers())
	id := goroutineID()
	held := slices.Clone(tracker.held[id])
	aside(func() {
		tracker.release(conn)
		tracker.acquire(conn, callers())
	})
	if pcs := tracker.stillHeld(id, held); pcs != nil {
		t.Fatalf("a connection given back and taken by another goroutine still counts, as taken here:\n%s", describe(pcs))
	}
}

func TestTheGuardCountsNoConnectionThePoolOpensForAWaiter(t *testing.T) {
	grace := releaseGrace
	releaseGrace = 50 * time.Millisecond
	t.Cleanup(func() { releaseGrace = grace })
	sqlDB := guardedDB(t)
	sqlDB.SetMaxOpenConns(2)
	var broken []*sql.Conn
	for range 2 {
		aside(func() {
			conn, err := sqlDB.Conn(context.Background())
			if err != nil {
				t.Error(err)
				return
			}
			broken = append(broken, conn)
		})
	}
	if t.Failed() {
		return
	}
	done := make(chan error)
	for range 2 {
		go func() {
			conn, err := sqlDB.Conn(context.Background())
			if err == nil {
				time.Sleep(10 * releaseGrace)
				err = conn.Close()
			}
			done <- err
		}()
	}
	for sqlDB.Stats().WaitCount < 2 {
		time.Sleep(time.Millisecond)
	}
	for _, conn := range broken {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}
