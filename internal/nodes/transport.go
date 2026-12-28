package nodes

import (
	"errors"
	"net"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

const tunnelFrameLimit = 32 << 10

var errTunnelFrameType = errors.New("nodes: tunnel frame is not binary")

var tunnelCodec = websocket.Codec{
	Marshal: func(v any) ([]byte, byte, error) { return v.([]byte), websocket.BinaryFrame, nil },
	Unmarshal: func(data []byte, kind byte, v any) error {
		if kind != websocket.BinaryFrame {
			return errTunnelFrameType
		}
		*v.(*[]byte) = data
		return nil
	},
}

type tunnelConn struct {
	ws        *websocket.Conn
	node      int64
	window    int
	readMu    sync.Mutex
	writeMu   sync.Mutex
	pending   []byte
	readErr   error
	closeOnce sync.Once
	doneOnce  sync.Once
	done      chan struct{}
}

func newTunnelConn(ws *websocket.Conn) *tunnelConn {
	ws.MaxPayloadBytes = tunnelFrameLimit
	return &tunnelConn{ws: ws, done: make(chan struct{})}
}

func (c *tunnelConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.readMu.Lock()
	defer c.readMu.Unlock()
	for len(c.pending) == 0 && c.readErr == nil {
		c.readErr = tunnelCodec.Receive(c.ws, &c.pending)
	}
	if c.readErr != nil {
		c.finish()
		return 0, c.readErr
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

func (c *tunnelConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	written := 0
	for len(p) > 0 {
		n := min(len(p), tunnelFrameLimit)
		if err := tunnelCodec.Send(c.ws, p[:n]); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

func (c *tunnelConn) Close() error {
	c.closeOnce.Do(func() {
		_ = c.ws.SetDeadline(time.Now())
		_ = c.ws.Close()
	})
	c.finish()
	return nil
}

func (c *tunnelConn) Done() <-chan struct{} { return c.done }

func (c *tunnelConn) finish() { c.doneOnce.Do(func() { close(c.done) }) }

func (c *tunnelConn) LocalAddr() net.Addr                { return c.ws.LocalAddr() }
func (c *tunnelConn) RemoteAddr() net.Addr               { return c.ws.RemoteAddr() }
func (c *tunnelConn) SetDeadline(t time.Time) error      { return c.ws.SetDeadline(t) }
func (c *tunnelConn) SetReadDeadline(t time.Time) error  { return c.ws.SetReadDeadline(t) }
func (c *tunnelConn) SetWriteDeadline(t time.Time) error { return c.ws.SetWriteDeadline(t) }
