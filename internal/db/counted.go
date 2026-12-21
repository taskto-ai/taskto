package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"

	"modernc.org/sqlite"
)

const (
	sqliteBusy   = 5
	sqliteLocked = 6
)

func OpenCounted(ctx context.Context, path string, onBusy func()) (*sql.DB, error) {
	return openWatched(ctx, path, defaultTxWatch(), countedWrap(onBusy))
}

func openCounted(ctx context.Context, path, dsn string, onBusy func()) (*sql.DB, error) {
	return openDSN(ctx, path, dsn, defaultTxWatch(), countedWrap(onBusy))
}

func countedWrap(onBusy func()) func(driver.Connector) driver.Connector {
	return func(inner driver.Connector) driver.Connector { return countedConnector{inner, onBusy} }
}

func IsBusy(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var e *sqlite.Error
	if !errors.As(err, &e) {
		return false
	}
	code := e.Code() & 0xff
	return code == sqliteBusy || code == sqliteLocked
}

type countedConnector struct {
	driver.Connector
	onBusy func()
}

func (c countedConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &countedConn{conn, c.onBusy}, nil
}

type countedConn struct {
	driver.Conn
	onBusy func()
}

func (c *countedConn) note(ctx context.Context, err error) error {
	if IsBusy(err) {
		if c.onBusy != nil {
			c.onBusy()
		}
		markBusy(ctx)
	}
	return err
}

func (c *countedConn) Unwrap() driver.Conn { return c.Conn }

func (c *countedConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil {
		return nil, c.note(ctx, err)
	}
	return &countedTx{tx, c, ctx}, nil
}

func (c *countedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	res, err := c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
	return res, c.note(ctx, err)
}

func (c *countedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
	return rows, c.note(ctx, err)
}

func (c *countedConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	stmt, err := c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
	if err != nil {
		return nil, c.note(ctx, err)
	}
	return &countedStmt{stmt, c}, nil
}

func (c *countedConn) Ping(ctx context.Context) error {
	return c.Conn.(driver.Pinger).Ping(ctx)
}

func (c *countedConn) ResetSession(ctx context.Context) error {
	return c.Conn.(driver.SessionResetter).ResetSession(ctx)
}

func (c *countedConn) IsValid() bool { return c.Conn.(driver.Validator).IsValid() }

type countedTx struct {
	driver.Tx
	conn *countedConn
	ctx  context.Context
}

func (t *countedTx) Commit() error { return t.conn.note(t.ctx, t.Tx.Commit()) }

type countedStmt struct {
	driver.Stmt
	conn *countedConn
}

func (s *countedStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	res, err := s.Stmt.(driver.StmtExecContext).ExecContext(ctx, args)
	return res, s.conn.note(ctx, err)
}

func (s *countedStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := s.Stmt.(driver.StmtQueryContext).QueryContext(ctx, args)
	return rows, s.conn.note(ctx, err)
}
