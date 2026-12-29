package nodes

import (
	"encoding/binary"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
)

const (
	quietQueue       = 256 << 10
	serverQueueLimit = 2 << 20

	h2Preface            = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"
	h2HeaderLen          = 9
	h2Data          byte = 0
	h2WindowUpdate  byte = 8
	h2InitialWindow      = 64<<10 - 1
	h2UpdateLen          = 4
)

func windowIn(queue int) int { return queue - queue/4 }

func windowFor(announced []string) int {
	if len(announced) != 1 {
		return windowIn(quietQueue)
	}
	queue, err := strconv.Atoi(announced[0])
	if err != nil || strconv.Itoa(queue) != announced[0] {
		return windowIn(quietQueue)
	}
	return windowIn(min(max(queue, quietQueue), serverQueueLimit))
}

type h2Frames struct {
	head [h2HeaderLen]byte
	have int
	left int
}

func (f *h2Frames) atBoundary() bool { return f.have == 0 && f.left == 0 }

func (f *h2Frames) kind() byte { return f.head[3] }

func (f *h2Frames) size() int {
	return int(f.head[0])<<16 | int(f.head[1])<<8 | int(f.head[2])
}

func (f *h2Frames) forConnection() bool {
	return binary.BigEndian.Uint32(f.head[5:])&(1<<31-1) == 0
}

func (f *h2Frames) header(p []byte) (n int, complete bool) {
	n = copy(f.head[f.have:], p)
	f.have += n
	if f.have < h2HeaderLen {
		return n, false
	}
	f.have = 0
	f.left = f.size()
	return n, true
}

func (f *h2Frames) payload(p []byte) int {
	n := min(f.left, len(p))
	f.left -= n
	return n
}

type h2Filter struct {
	frames h2Frames
	update []byte
	data   func(n int)
	grant  func(n int) int
}

func (f *h2Filter) pass(out, p []byte) []byte {
	for len(p) > 0 {
		if f.frames.left == 0 {
			n, complete := f.frames.header(p)
			p = p[n:]
			if complete && !f.windowUpdate() {
				out = append(out, f.frames.head[:]...)
			}
			continue
		}
		n := f.frames.payload(p)
		switch {
		case f.windowUpdate():
			f.update = append(f.update, p[:n]...)
			if f.frames.left == 0 {
				out = f.passUpdate(out)
			}
		case f.frames.kind() == h2Data:
			f.data(n)
			out = append(out, p[:n]...)
		default:
			out = append(out, p[:n]...)
		}
		p = p[n:]
	}
	return out
}

func (f *h2Filter) windowUpdate() bool {
	return f.frames.kind() == h2WindowUpdate && f.frames.forConnection() && f.frames.size() == h2UpdateLen
}

func (f *h2Filter) passUpdate(out []byte) []byte {
	n := f.grant(int(binary.BigEndian.Uint32(f.update) & (1<<31 - 1)))
	f.update = f.update[:0]
	if n <= 0 {
		return out
	}
	return appendUpdate(out, n)
}

func appendUpdate(b []byte, n int) []byte {
	b = append(b, 0, 0, h2UpdateLen, h2WindowUpdate, 0, 0, 0, 0, 0)
	return binary.BigEndian.AppendUint32(b, uint32(int64(n)&(1<<31-1)))
}

type windowConn struct {
	net.Conn
	window int

	in      h2Filter
	arrived []byte
	credit  atomic.Int64
	upload  atomic.Int64

	writing sync.Mutex
	preface int
	out     h2Filter
}

func newWindowConn(conn net.Conn, window int) *windowConn {
	c := &windowConn{Conn: conn, window: window, preface: len(h2Preface)}
	c.in = h2Filter{data: func(n int) { c.credit.Add(int64(n)) }, grant: c.uploadGrant}
	c.out = h2Filter{data: func(n int) { c.upload.Add(-int64(n)) }, grant: func(int) int { return 0 }}
	c.credit.Store(int64(window - h2InitialWindow))
	c.upload.Store(h2InitialWindow)
	return c
}

func (c *windowConn) uploadGrant(n int) int {
	room := int64(c.window) - c.upload.Load()
	granted := max(0, min(int64(n), room))
	c.upload.Add(granted)
	return int(granted)
}

func (c *windowConn) creditDue() bool { return c.credit.Load() >= int64(c.window/16) }

func (c *windowConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(c.arrived) == 0 {
		n, err := c.Conn.Read(p)
		c.arrived = c.in.pass(c.arrived, p[:n])
		c.returnCredit()
		if err != nil && len(c.arrived) == 0 {
			return 0, err
		}
	}
	n := copy(p, c.arrived)
	c.arrived = c.arrived[:copy(c.arrived, c.arrived[n:])]
	return n, nil
}

func (c *windowConn) returnCredit() {
	for c.creditDue() && c.writing.TryLock() {
		update := c.appendCredit(nil)
		var err error
		if len(update) > 0 {
			_, err = c.Conn.Write(update)
		}
		c.writing.Unlock()
		if err != nil || len(update) == 0 {
			return
		}
	}
}

func (c *windowConn) appendCredit(b []byte) []byte {
	if c.preface > 0 || !c.out.frames.atBoundary() || !c.creditDue() {
		return b
	}
	return appendUpdate(b, int(c.credit.Swap(0)))
}

func (c *windowConn) Write(p []byte) (int, error) {
	c.writing.Lock()
	out := c.appendCredit(c.rewrite(p))
	var err error
	if len(out) > 0 {
		_, err = c.Conn.Write(out)
	}
	c.writing.Unlock()
	if err != nil {
		return 0, err
	}
	c.returnCredit()
	return len(p), nil
}

func (c *windowConn) rewrite(p []byte) []byte {
	out := make([]byte, 0, len(p))
	n := min(c.preface, len(p))
	c.preface -= n
	return c.out.pass(append(out, p[:n]...), p[n:])
}
