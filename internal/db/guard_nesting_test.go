//go:build dbguard

package db_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"path/filepath"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbguard"
	"taskto.ai/taskto/internal/db/dbtest"
)

func holdTheFirst(t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	tx, err := sqlDB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
}

func takeTheSecond(t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	if err := sqlDB.QueryRow(`SELECT 1`).Scan(new(int)); err != nil {
		t.Fatal(err)
	}
}

func announceTheSecond(*testing.T, *sql.DB) { dbguard.WillConnect() }

func keepTwoIdle(t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	sqlDB.SetMaxIdleConns(2)
	var conns [2]*sql.Conn
	for i := range conns {
		var err error
		dbtest.Apart(func() { conns[i], err = sqlDB.Conn(context.Background()) })
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, conn := range conns {
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func holdOneThatThePoolOpened(t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	sqlDB.SetMaxOpenConns(1)
	var broken *sql.Conn
	var err error
	dbtest.Apart(func() { broken, err = sqlDB.Conn(context.Background()) })
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for sqlDB.Stats().WaitCount == 0 {
			time.Sleep(time.Millisecond)
		}
		_ = broken.Raw(func(any) error { return driver.ErrBadConn })
	}()
	holdTheFirst(t, sqlDB)
	sqlDB.SetMaxOpenConns(2)
}

func TestTheGuardEndsATestThatNestsAConnection(t *testing.T) {
	nothing := func(*testing.T, *sql.DB) {}
	for _, c := range []struct {
		name                string
		before, first, then func(*testing.T, *sql.DB)
	}{
		{"new", nothing, holdTheFirst, takeTheSecond},
		{"reused", keepTwoIdle, holdTheFirst, takeTheSecond},
		{"announced", nothing, holdTheFirst, announceTheSecond},
		{"opened by the pool", nothing, holdOneThatThePoolOpened, takeTheSecond},
	} {
		t.Run(c.name, func(t *testing.T) {
			dbtest.EndsTheRun(t, "holdTheFirst", "TheSecond", func() {
				sqlDB, err := db.Open(context.Background(), filepath.Join(t.TempDir(), db.FileName))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = sqlDB.Close() })
				c.before(t, sqlDB)
				c.first(t, sqlDB)
				c.then(t, sqlDB)
			})
		})
	}
}
