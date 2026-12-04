package nodes

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"sync"
	"testing"

	"modernc.org/sqlite"
)

const hookDriverName = "sqlite-nodes-hook"

var (
	hookOnce  sync.Once
	hooksLock sync.Mutex
	hooks     = map[string]func(query string){}
)

type hookDriver struct{ inner sqlite.Driver }

func (d *hookDriver) Open(name string) (driver.Conn, error) {
	conn, err := d.inner.Open(name)
	if err != nil {
		return nil, err
	}
	hooksLock.Lock()
	before := hooks[name]
	hooksLock.Unlock()
	return hookConn{Conn: conn, before: before}, nil
}

type hookConn struct {
	driver.Conn
	before func(query string)
}

func (c hookConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if c.before != nil {
		c.before(query)
	}
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func hooked(t *testing.T, path string, before func(query string)) *sql.DB {
	t.Helper()
	hookOnce.Do(func() { sql.Register(hookDriverName, &hookDriver{}) })
	dsn := "file:" + path
	hooksLock.Lock()
	hooks[dsn] = before
	hooksLock.Unlock()
	d, err := sql.Open(hookDriverName, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func onceOnGrantRead(do func()) func(string) {
	var once sync.Once
	return func(query string) {
		if strings.Contains(query, "node_workspaces") {
			once.Do(do)
		}
	}
}

func afterTheGrantReadBeforeTheWrite(do func()) func(string) {
	var mu sync.Mutex
	seen, done := false, false
	return func(query string) {
		mu.Lock()
		defer mu.Unlock()
		if strings.Contains(query, "node_workspaces") {
			seen = true
			return
		}
		if seen && !done && strings.Contains(query, "FROM users WHERE email") {
			done = true
			do()
		}
	}
}
