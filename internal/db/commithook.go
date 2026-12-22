package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
)

type BeforeCommit func(ctx context.Context, c TxConn) error

type TxConn struct {
	conn driver.Conn
	ctx  context.Context
}

func (c TxConn) Exec(query string, args ...any) (int64, error) {
	res, err := c.conn.(driver.ExecerContext).ExecContext(c.ctx, query, named(args))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (c TxConn) Query(query string, args ...any) ([][]driver.Value, error) {
	rows, err := c.conn.(driver.QueryerContext).QueryContext(c.ctx, query, named(args))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]driver.Value
	for {
		row := make([]driver.Value, len(rows.Columns()))
		err := rows.Next(row)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
}

func named(args []any) []driver.NamedValue {
	out := make([]driver.NamedValue, len(args))
	for i, a := range args {
		out[i] = driver.NamedValue{Ordinal: i + 1, Value: a}
	}
	return out
}

func OpenServer(ctx context.Context, path string, onBusy func(), before BeforeCommit) (*sql.DB, error) {
	return openWatched(ctx, path, defaultTxWatch(), func(inner driver.Connector) driver.Connector {
		return countedConnector{Connector: inner, onBusy: onBusy, before: before}
	})
}

func (t *countedTx) runBefore() error {
	if t.conn.before == nil || t.readOnly {
		return nil
	}
	ctx := context.WithoutCancel(t.ctx)
	returned := false
	defer func() {
		if !returned {
			_ = t.Rollback()
		}
	}()
	err := t.conn.before(ctx, TxConn{conn: t.conn.Conn, ctx: ctx})
	returned = true
	if err != nil {
		return errors.Join(err, t.Rollback())
	}
	return nil
}
