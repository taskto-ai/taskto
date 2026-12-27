package nodes

import (
	"encoding/binary"
	"net"
	"sync"
	"sync/atomic"
)

const (
	tunnelWindow       = linkInboxLimit - linkInboxLimit/4
	tunnelWindowReturn = tunnelWindow / 16

	h2Preface            = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"
	h2HeaderLen          = 9
	h2Data          byte = 0
	h2WindowUpdate  byte = 8
	h2InitialWindow      = 64<<10 - 1
)

type h2Frames struct {
	head [h2HeaderLen]byte
	have int
	left int
}

func (f *h2Frames) atBoundary() bool { return f.have == 0 && f.left == 0 }

func (f *h2Frames) kind() byte { return f.head[3] }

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
	f.left = int(f.head[0])<<16 | int(f.head[1])<<8 | int(f.head[2])
	return n, true
}

func (f *h2Frames) payload(p []byte) int {
	n := min(f.left, len(p))
	f.left -= n
	return n
}

type windowConn struct {
	net.Conn

	in     h2Frames
	credit atomic.Int64

	writing sync.Mutex
	preface int
	out     h2Frames
	drop    bool
}

func newWindowConn(conn net.Conn) *windowConn {
	c := &windowConn{Conn: conn, preface: len(h2Preface)}
	c.credit.Store(tunnelWindow - h2InitialWindow)
	return c
}

func (c *windowConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if arrived := c.arrivedData(p[:n]); arrived > 0 && c.credit.Add(int64(arrived)) >= tunnelWindowReturn {
		c.returnCredit()
	}
	return n, err
}

func (c *windowConn) arrivedData(p []byte) int {
	arrived := 0
	for len(p) > 0 {
		if c.in.left == 0 {
			n, _ := c.in.header(p)
			p = p[n:]
			continue
		}
		n := c.in.payload(p)
		if c.in.kind() == h2Data {
			arrived += n
		}
		p = p[n:]
	}
	return arrived
}

func (c *windowConn) returnCredit() {
	for c.credit.Load() >= tunnelWindowReturn && c.writing.TryLock() {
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
	if c.preface > 0 || !c.out.atBoundary() || c.credit.Load() < tunnelWindowReturn {
		return b
	}
	b = append(b, 0, 0, 4, h2WindowUpdate, 0, 0, 0, 0, 0)
	return binary.BigEndian.AppendUint32(b, uint32(c.credit.Swap(0)&(1<<31-1)))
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
	out := make([]byte, 0, len(p)+h2HeaderLen+4)
	n := min(c.preface, len(p))
	c.preface -= n
	out, p = append(out, p[:n]...), p[n:]
	for len(p) > 0 {
		if c.out.left == 0 {
			n, complete := c.out.header(p)
			p = p[n:]
			if !complete {
				break
			}
			c.drop = c.out.kind() == h2WindowUpdate && c.out.forConnection()
			if !c.drop {
				out = append(out, c.out.head[:]...)
			}
			continue
		}
		n := c.out.payload(p)
		if !c.drop {
			out = append(out, p[:n]...)
		}
		p = p[n:]
	}
	return out
}
