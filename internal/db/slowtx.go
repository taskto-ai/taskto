package db

import (
	"context"
	"database/sql/driver"
	"log/slog"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	slowTxThreshold = time.Second
	slowTxFrames    = 3
	slowTxDepth     = 24
	modulePrefix    = "taskto.ai/taskto/"
)

type txWatch struct {
	threshold time.Duration
	report    func(held time.Duration, pcs []uintptr)
}

func defaultTxWatch() txWatch {
	return txWatch{
		threshold: slowTxThreshold,
		report: func(held time.Duration, pcs []uintptr) {
			logSlowTx(slog.Default(), held, pcs)
		},
	}
}

func logSlowTx(logger *slog.Logger, held time.Duration, pcs []uintptr) {
	logger.Warn("slow write transaction", "held", held.Round(time.Millisecond), "caller", callerOf(pcs))
}

func callerOf(pcs []uintptr) string {
	frames := runtime.CallersFrames(pcs)
	var out []string
	for len(out) < slowTxFrames {
		frame, more := frames.Next()
		if frame.Function != "" && !skippedFrame(frame.Function) {
			name := strings.TrimPrefix(frame.Function, modulePrefix)
			out = append(out, name+" "+filepath.Base(frame.File)+":"+strconv.Itoa(frame.Line))
		}
		if !more {
			break
		}
	}
	return strings.Join(out, " < ")
}

func skippedFrame(function string) bool {
	return strings.HasPrefix(function, "database/sql.") ||
		strings.Contains(function, "timedConn") ||
		strings.Contains(function, "guardConn") ||
		strings.HasPrefix(function, "runtime.")
}

type timedConnector struct {
	driver.Connector
	watch txWatch
}

func (c timedConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &timedConn{Conn: conn, watch: c.watch}, nil
}

type timedConn struct {
	driver.Conn
	watch txWatch
}

func (c *timedConn) Unwrap() driver.Conn { return c.Conn }

func (c *timedConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	var pcs []uintptr
	if !opts.ReadOnly {
		buf := make([]uintptr, slowTxDepth)
		pcs = buf[:runtime.Callers(2, buf)]
	}
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil || opts.ReadOnly {
		return tx, err
	}
	return &timedTx{Tx: tx, watch: c.watch, pcs: pcs, begun: time.Now()}, nil
}

func (c *timedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c *timedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c *timedConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
}

func (c *timedConn) Ping(ctx context.Context) error {
	return c.Conn.(driver.Pinger).Ping(ctx)
}

func (c *timedConn) ResetSession(ctx context.Context) error {
	return c.Conn.(driver.SessionResetter).ResetSession(ctx)
}

func (c *timedConn) IsValid() bool { return c.Conn.(driver.Validator).IsValid() }

type timedTx struct {
	driver.Tx
	watch txWatch
	pcs   []uintptr
	begun time.Time
}

func (t *timedTx) Commit() error {
	err := t.Tx.Commit()
	t.finish()
	return err
}

func (t *timedTx) Rollback() error {
	err := t.Tx.Rollback()
	t.finish()
	return err
}

func (t *timedTx) finish() {
	if held := time.Since(t.begun); held >= t.watch.threshold {
		t.watch.report(held, t.pcs)
	}
}
