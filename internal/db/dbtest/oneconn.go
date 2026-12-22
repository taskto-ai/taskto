package dbtest

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

var oneConnectionWait = time.Minute

func OnOneConnection(t testing.TB, sqlDB *sql.DB, f func()) {
	t.Helper()
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.SetMaxOpenConns(0)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
		return
	case <-time.After(oneConnectionWait):
	}
	sqlDB.SetMaxOpenConns(0)
	release(sqlDB, done)
	t.Fatalf("the call did not end in %s on a pool of one connection: it waits for a second connection while it holds the only one", oneConnectionWait)
}

func release(sqlDB *sql.DB, done <-chan struct{}) {
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if conn, err := sqlDB.Conn(context.Background()); err == nil {
			_ = conn.Close()
		}
		select {
		case <-done:
			return
		case <-tick.C:
		}
	}
}
