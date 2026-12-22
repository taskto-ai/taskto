package db

import (
	"container/list"
	"context"
	"database/sql/driver"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	errWriteQueue    = errors.New("database is busy: the write waited its whole time for its turn")
	errReadOnlyWrite = errors.New("a read-only transaction can't write")
	errTextBegin     = errors.New("a transaction begins with BeginTx, not with a statement")
)

type writeQueue struct {
	mu      sync.Mutex
	taken   bool
	waiting list.List
}

func (q *writeQueue) take(ctx context.Context, wait time.Duration) (waited time.Duration, err error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	q.mu.Lock()
	if !q.taken {
		q.taken = true
		q.mu.Unlock()
		return 0, nil
	}
	began := time.Now()
	turn := make(chan struct{})
	place := q.waiting.PushBack(turn)
	q.mu.Unlock()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-turn:
		return time.Since(began), nil
	case <-ctx.Done():
		return 0, q.leave(place, turn, ctx.Err())
	case <-timer.C:
		return 0, q.leave(place, turn, errWriteQueue)
	}
}

func (q *writeQueue) leave(place *list.Element, turn chan struct{}, err error) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	select {
	case <-turn:
		q.next()
	default:
		q.waiting.Remove(place)
	}
	return err
}

func (q *writeQueue) give() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.next()
}

func (q *writeQueue) next() {
	first := q.waiting.Front()
	if first == nil {
		q.taken = false
		return
	}
	close(q.waiting.Remove(first).(chan struct{}))
}

type queuedConnector struct {
	driver.Connector
	queue *writeQueue
	wait  time.Duration
}

func queued(c driver.Connector, dsn string) driver.Connector {
	return queuedConnector{Connector: c, queue: &writeQueue{}, wait: busyWaitOf(dsn)}
}

func busyWaitOf(dsn string) time.Duration {
	_, query, _ := strings.Cut(dsn, "?")
	values, _ := url.ParseQuery(query)
	ms, _ := strconv.ParseInt(values.Get("_busy_timeout"), 10, 64)
	return time.Duration(ms) * time.Millisecond
}

func (c queuedConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &queuedConn{Conn: conn, queue: c.queue, wait: c.wait}, nil
}

type queuedConn struct {
	driver.Conn
	queue     *writeQueue
	wait      time.Duration
	uses      int
	inTx      bool
	readOnly  bool
	shortened bool
	broken    bool
}

func (c *queuedConn) Unwrap() driver.Conn { return c.Conn }

func (c *queuedConn) enter(ctx context.Context) error {
	if c.uses > 0 {
		c.uses++
		return nil
	}
	waited, err := c.queue.take(ctx, c.wait)
	if err != nil {
		return err
	}
	c.uses = 1
	if err := c.shortenWait(waited); err != nil {
		c.leave()
		return err
	}
	return nil
}

func (c *queuedConn) leave() {
	if c.uses == 0 {
		return
	}
	if c.uses--; c.uses == 0 {
		c.queue.give()
		c.restoreWait()
	}
}

func (c *queuedConn) leaveForGood() {
	if c.uses > 0 {
		c.uses = 0
		c.queue.give()
	}
}

func (c *queuedConn) shortenWait(waited time.Duration) error {
	if waited < c.wait/50 {
		return nil
	}
	c.shortened = true
	return c.setWait(max(c.wait-waited, time.Millisecond))
}

func (c *queuedConn) restoreWait() {
	if c.shortened {
		c.shortened = false
		c.broken = c.setWait(c.wait) != nil
	}
}

func (c *queuedConn) setWait(d time.Duration) error {
	_, err := c.Conn.(driver.ExecerContext).ExecContext(context.Background(), "PRAGMA busy_timeout = "+strconv.FormatInt(d.Milliseconds(), 10), nil)
	return err
}

func (c *queuedConn) refuses(v verb) error {
	switch {
	case v&begins != 0 && !c.inTx:
		return errTextBegin
	case v&writes != 0 && c.readOnly:
		return errReadOnlyWrite
	}
	return nil
}

func whileOpen[T any](c *queuedConn, open func() (T, error)) (opened T, err error) {
	isOpen := false
	defer func() {
		if !isOpen {
			c.leave()
		}
	}()
	opened, err = open()
	isOpen = err == nil
	return opened, err
}

func (c *queuedConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	begin := func() (driver.Tx, error) { return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts) }
	var tx driver.Tx
	var err error
	if opts.ReadOnly {
		tx, err = begin()
	} else if err = c.enter(ctx); err == nil {
		tx, err = whileOpen(c, begin)
	}
	if err != nil {
		return nil, err
	}
	c.inTx, c.readOnly = true, opts.ReadOnly
	return &queuedTx{Tx: tx, conn: c, readOnly: opts.ReadOnly}, nil
}

type queuedTx struct {
	driver.Tx
	conn     *queuedConn
	readOnly bool
}

func (t *queuedTx) end() {
	t.conn.inTx, t.conn.readOnly = false, false
	if !t.readOnly {
		t.conn.leave()
	}
}

func (t *queuedTx) Commit() error {
	defer t.end()
	return t.Tx.Commit()
}

func (t *queuedTx) Rollback() error {
	defer t.end()
	return t.Tx.Rollback()
}

func (c *queuedConn) exec(ctx context.Context, v verb, run func() (driver.Result, error)) (driver.Result, error) {
	if err := c.refuses(v); err != nil {
		return nil, err
	}
	if v&writes == 0 {
		return run()
	}
	if err := c.enter(ctx); err != nil {
		return nil, err
	}
	defer c.leave()
	return run()
}

func (c *queuedConn) query(ctx context.Context, v verb, run func() (driver.Rows, error)) (driver.Rows, error) {
	if err := c.refuses(v); err != nil {
		return nil, err
	}
	if v&writes == 0 {
		return run()
	}
	if err := c.enter(ctx); err != nil {
		return nil, err
	}
	rows, err := whileOpen(c, run)
	if err != nil {
		return nil, err
	}
	return &queuedRows{Rows: rows, conn: c}, nil
}

type queuedRows struct {
	driver.Rows
	conn *queuedConn
}

func (r *queuedRows) Close() error {
	defer r.conn.leave()
	return r.Rows.Close()
}

func (c *queuedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.exec(ctx, verbOf(query), func() (driver.Result, error) {
		return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
	})
}

func (c *queuedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return c.query(ctx, verbOf(query), func() (driver.Rows, error) {
		return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
	})
}

func (c *queuedConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	stmt, err := c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return &queuedStmt{Stmt: stmt, conn: c, verb: verbOf(query)}, nil
}

type queuedStmt struct {
	driver.Stmt
	conn *queuedConn
	verb verb
}

func (s *queuedStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	return s.conn.exec(ctx, s.verb, func() (driver.Result, error) {
		return s.Stmt.(driver.StmtExecContext).ExecContext(ctx, args)
	})
}

func (s *queuedStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return s.conn.query(ctx, s.verb, func() (driver.Rows, error) {
		return s.Stmt.(driver.StmtQueryContext).QueryContext(ctx, args)
	})
}

func (c *queuedConn) Ping(ctx context.Context) error { return c.Conn.(driver.Pinger).Ping(ctx) }

func (c *queuedConn) ResetSession(ctx context.Context) error {
	c.inTx, c.readOnly = false, false
	c.leaveForGood()
	c.restoreWait()
	return c.Conn.(driver.SessionResetter).ResetSession(ctx)
}

func (c *queuedConn) IsValid() bool { return !c.broken && c.Conn.(driver.Validator).IsValid() }

func (c *queuedConn) Close() error {
	defer c.leaveForGood()
	return c.Conn.Close()
}
