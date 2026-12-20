package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"sync/atomic"

	"modernc.org/sqlite"
)

const sqliteInsert = 18

type InsertObserver struct {
	table string
	fn    atomic.Pointer[func([]int64)]
}

func NewInsertObserver(table string) *InsertObserver {
	return &InsertObserver{table: table}
}

func (o *InsertObserver) Notify(fn func(rowids []int64)) {
	if fn == nil {
		o.fn.Store(nil)
		return
	}
	o.fn.Store(&fn)
}

func (o *InsertObserver) deliver(rowids []int64) {
	if fn := o.fn.Load(); fn != nil {
		(*fn)(rowids)
	}
}

func OpenObserved(ctx context.Context, path string, o *InsertObserver) (*sql.DB, error) {
	dsn, err := dsn(path)
	if err != nil {
		return nil, err
	}
	inner, err := sqlite.NewConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	sqlDB := sql.OpenDB(observedConnector{inner, o})
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	return sqlDB, nil
}

type observedConnector struct {
	driver.Connector
	o *InsertObserver
}

func (c observedConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	hooks, ok := conn.(sqlite.HookRegisterer)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("the sqlite driver offers no commit hooks")
	}
	pending := map[int64]struct{}{}
	hooks.RegisterPreUpdateHook(func(d sqlite.SQLitePreUpdateData) {
		if d.Op == sqliteInsert && d.TableName == c.o.table {
			pending[d.NewRowID] = struct{}{}
		}
	})
	hooks.RegisterCommitHook(func() int32 {
		if len(pending) > 0 {
			ids := make([]int64, 0, len(pending))
			for id := range pending {
				ids = append(ids, id)
			}
			clear(pending)
			c.o.deliver(ids)
		}
		return 0
	})
	hooks.RegisterRollbackHook(func() { clear(pending) })
	return conn, nil
}
