package nodes

import (
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

// tunnelFrameLimit bounds both the allocation for an incoming frame and each
// outgoing frame. HTTP/2 is a byte stream; WebSocket frame boundaries are not
// visible to its caller.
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

// tunnelConn owns ws. Callers must not use ws after handing it over.
// One reader and one writer can run concurrently; Close interrupts both.
type tunnelConn struct {
	ws        *websocket.Conn
	readMu    sync.Mutex
	writeMu   sync.Mutex
	pending   []byte
	readErr   error
	closeOnce sync.Once
	closeErr  error
}

func newTunnelConn(ws *websocket.Conn) *tunnelConn {
	ws.MaxPayloadBytes = tunnelFrameLimit
	return &tunnelConn{ws: ws}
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
		// Unblock a write before websocket.Close takes its write lock. Close
		// always closes the underlying connection even if its close frame fails.
		_ = c.ws.SetDeadline(time.Now())
		err := c.ws.Close()
		var ne net.Error
		if err != nil && (!errors.As(err, &ne) || !ne.Timeout()) && !errors.Is(err, io.EOF) {
			c.closeErr = err
		}
	})
	return c.closeErr
}
func (c *tunnelConn) LocalAddr() net.Addr                { return c.ws.LocalAddr() }
func (c *tunnelConn) RemoteAddr() net.Addr               { return c.ws.RemoteAddr() }
func (c *tunnelConn) SetDeadline(t time.Time) error      { return c.ws.SetDeadline(t) }
func (c *tunnelConn) SetReadDeadline(t time.Time) error  { return c.ws.SetReadDeadline(t) }
func (c *tunnelConn) SetWriteDeadline(t time.Time) error { return c.ws.SetWriteDeadline(t) }
