//go:build dbguard

package db

import (
	"bytes"
	"context"
	"database/sql/driver"
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/db/dbguard"
)

const (
	nestedExit  = 3
	releasePoll = 5 * time.Millisecond
	poolOpener  = "database/sql.(*DB).openNewConnection"
)

var releaseGrace = 2 * time.Second

var holding struct {
	mu       sync.Mutex
	trackers map[*nestingTracker]bool
}

func (t *nestingTracker) listed(on bool) {
	holding.mu.Lock()
	defer holding.mu.Unlock()
	if !on {
		delete(holding.trackers, t)
		return
	}
	if holding.trackers == nil {
		holding.trackers = map[*nestingTracker]bool{}
	}
	holding.trackers[t] = true
}

func init() { dbguard.OnWillConnect(refuseAnAnnouncedConnection) }

func refuseAnAnnouncedConnection() {
	id := goroutineID()
	holding.mu.Lock()
	trackers := slices.Collect(maps.Keys(holding.trackers))
	holding.mu.Unlock()
	for _, t := range trackers {
		t.mu.Lock()
		held := slices.Clone(t.held[id])
		t.mu.Unlock()
		t.refuseWhileHeld(id, held, callers())
	}
}

type nestingTracker struct {
	mu   sync.Mutex
	held map[int64][]*guardConn
}

type guardConnector struct {
	driver.Connector
	t *nestingTracker
}

func guarded(c driver.Connector) driver.Connector {
	return guardConnector{Connector: c, t: &nestingTracker{held: map[int64][]*guardConn{}}}
}

func (c guardConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	g := &guardConn{Conn: conn, t: c.t}
	if pcs := callers(); !openedByThePool(pcs) {
		c.t.acquire(g, pcs)
	}
	return g, nil
}

type guardConn struct {
	driver.Conn
	t      *nestingTracker
	holder int64
	pcs    []uintptr
	out    bool
}

func goroutineID() int64 {
	buf := make([]byte, 64)
	buf = buf[:runtime.Stack(buf, false)]
	buf = bytes.TrimPrefix(buf, []byte("goroutine "))
	id, _ := strconv.ParseInt(string(buf[:bytes.IndexByte(buf, ' ')]), 10, 64)
	return id
}

func callers() []uintptr {
	pcs := make([]uintptr, 160)
	return pcs[:runtime.Callers(3, pcs)]
}

func describe(pcs []uintptr) string {
	var b strings.Builder
	frames := runtime.CallersFrames(pcs)
	for {
		f, more := frames.Next()
		if !strings.HasPrefix(f.Function, "database/sql") && !strings.HasPrefix(f.Function, "runtime.") {
			fmt.Fprintf(&b, "%s\n\t%s:%d\n", f.Function, f.File, f.Line)
		}
		if !more {
			return b.String()
		}
	}
}

func openedByThePool(pcs []uintptr) bool {
	frames := runtime.CallersFrames(pcs)
	for {
		f, more := frames.Next()
		if f.Function == poolOpener {
			return true
		}
		if !more {
			return false
		}
	}
}

func (t *nestingTracker) acquire(c *guardConn, pcs []uintptr) {
	id := goroutineID()
	t.mu.Lock()
	others := slices.Clone(t.held[id])
	c.holder, c.pcs, c.out = id, pcs, true
	t.held[id] = append(t.held[id], c)
	t.listed(true)
	t.mu.Unlock()
	t.refuseWhileHeld(id, others, pcs)
}

func (t *nestingTracker) use(c *guardConn) {
	t.mu.Lock()
	out := c.out
	t.mu.Unlock()
	if !out {
		t.acquire(c, callers())
	}
}

func (t *nestingTracker) refuseWhileHeld(id int64, others []*guardConn, pcs []uintptr) {
	if first := t.stillHeld(id, others); first != nil {
		_, _ = os.Stderr.WriteString(nesting(first, pcs))
		os.Exit(nestedExit)
	}
}

func (t *nestingTracker) stillHeld(id int64, conns []*guardConn) []uintptr {
	for deadline := time.Now().Add(releaseGrace); ; time.Sleep(releasePoll) {
		var pcs []uintptr
		t.mu.Lock()
		for _, c := range conns {
			if c.out && c.holder == id {
				pcs = c.pcs
				break
			}
		}
		t.mu.Unlock()
		if pcs == nil || time.Now().After(deadline) {
			return pcs
		}
	}
}

func (t *nestingTracker) release(c *guardConn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !c.out {
		return
	}
	c.out = false
	t.held[c.holder] = slices.DeleteFunc(t.held[c.holder], func(held *guardConn) bool { return held == c })
	if len(t.held[c.holder]) == 0 {
		delete(t.held, c.holder)
	}
	if len(t.held) == 0 {
		t.listed(false)
	}
}

func nesting(first, second []uintptr) string {
	return fmt.Sprintf("dbguard: a goroutine took a second database connection while it held one\n--- the connection it held was taken here:\n%s\n--- the second one here:\n%s\n", describe(first), describe(second))
}

func (c *guardConn) Unwrap() driver.Conn { return c.Conn }

func (c *guardConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.t.use(c)
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

func (c *guardConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.t.use(c)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c *guardConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.t.use(c)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c *guardConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	c.t.use(c)
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
}

func (c *guardConn) Ping(ctx context.Context) error {
	c.t.use(c)
	return c.Conn.(driver.Pinger).Ping(ctx)
}

func (c *guardConn) ResetSession(ctx context.Context) error {
	c.t.acquire(c, callers())
	return c.Conn.(driver.SessionResetter).ResetSession(ctx)
}

func (c *guardConn) IsValid() bool {
	c.t.release(c)
	return c.Conn.(driver.Validator).IsValid()
}

func (c *guardConn) Close() error {
	c.t.release(c)
	return c.Conn.Close()
}
