package nodes

import (
	"context"
	"errors"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

var (
	errLinkTunnelNumbers  = errors.New("the link has no tunnel numbers left")
	errGateAccountChanged = errors.New("the pairing record is of another account, server or pairing than the one pinned")
)

type gateTunnelState struct {
	id         uint32
	conn       net.Conn
	inbox      *inbox
	nodeClosed atomic.Bool

	writeMu sync.Mutex
	writing bool
	shut    bool
}

func (t *gateTunnelState) close() {
	t.writeMu.Lock()
	t.shut = true
	t.writeMu.Unlock()
	_ = t.conn.Close()
}

func (t *gateTunnelState) deliver(p []byte, idle time.Duration) error {
	t.writeMu.Lock()
	if t.shut {
		t.writeMu.Unlock()
		return net.ErrClosed
	}
	t.writing = true
	err := t.conn.SetWriteDeadline(time.Now().Add(idle))
	t.writeMu.Unlock()
	if err == nil {
		_, err = t.conn.Write(p)
	}
	t.writeMu.Lock()
	t.writing = false
	t.writeMu.Unlock()
	return err
}

func (t *gateTunnelState) refreshWriteDeadline(deadline time.Time) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if t.shut {
		return net.ErrClosed
	}
	if t.writing {
		return nil
	}
	return t.conn.SetWriteDeadline(deadline)
}

type gateLink struct {
	writer *linkWriter
	reader linkReader
	idle   time.Duration
	inbox  int

	ops gateOperations

	workers sync.WaitGroup

	mu       sync.Mutex
	pin      gatePin
	current  *gateTunnelState
	last     uint32
	inflight map[uint32]struct{}
}

func newGateLink(peer net.Conn, idle time.Duration, limits linkLimits) *gateLink {
	limits = limits.filled()
	return &gateLink{
		writer: &linkWriter{conn: peer, limit: limits.write},
		reader: linkReader{conn: peer, within: limits.frame},
		idle:   idle,
		inbox:  limits.inbox,
	}
}

func (g *gateLink) sendPin(pin gatePin) error {
	g.mu.Lock()
	g.pin = pin
	g.mu.Unlock()
	return g.writer.writePin(encodePinFrame(pin.account, pin.mark))
}

func (g *gateLink) pinned() gatePin {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.pin
}

func (g *gateLink) sendNoGrant() error {
	return g.writer.write(frameStop, stopNoGrant, nil)
}

func (g *gateLink) sendStop() error {
	return g.writer.write(frameStop, stopRevoked, nil)
}

func (g *gateLink) readLoop(ctx context.Context) error {
	for {
		f, err := g.reader.next()
		if err != nil {
			return err
		}
		switch f.kind {
		case frameData:
			t, err := g.target(f.id)
			if err != nil {
				return err
			}
			if t != nil {
				t.inbox.push(f.payload)
			}
		case frameClose:
			t, err := g.target(f.id)
			if err != nil {
				return err
			}
			if t != nil {
				t.nodeClosed.Store(true)
				t.close()
			}
		case frameRequest:
			if err := g.request(ctx, f); err != nil {
				return err
			}
		default:
			return errLinkFrame
		}
	}
}

func (g *gateLink) target(id uint32) (*gateTunnelState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.current != nil && g.current.id == id {
		return g.current, nil
	}
	if id <= g.last {
		return nil, nil
	}
	return nil, errLinkFrame
}

func (g *gateLink) open(tunnel net.Conn) (*gateTunnelState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.last == math.MaxUint32 {
		return nil, errLinkTunnelNumbers
	}
	g.last++
	t := &gateTunnelState{id: g.last, conn: tunnel}
	t.inbox = startInbox(g.inbox, func(p []byte) error {
		return t.deliver(p, g.idle)
	}, t.close)
	g.current = t
	return t, nil
}

func (g *gateLink) carry(ctx context.Context, tunnel net.Conn, now func() time.Time) (time.Duration, error) {
	t, err := g.open(tunnel)
	if err != nil {
		_ = tunnel.Close()
		return 0, err
	}
	started := now()
	stop := context.AfterFunc(ctx, t.close)
	linkErr := g.writer.write(frameOpen, t.id, nil)
	if linkErr == nil {
		linkErr = g.pump(t)
	}
	if errors.Is(linkErr, errTunnelEnded) {
		linkErr = nil
	}
	lived := now().Sub(started)
	stop()
	t.close()
	t.inbox.close()
	<-t.inbox.done
	g.mu.Lock()
	g.current = nil
	g.mu.Unlock()
	if linkErr == nil && !t.nodeClosed.Load() {
		linkErr = g.writer.write(frameClose, t.id, nil)
	}
	return lived, linkErr
}

func (g *gateLink) pump(t *gateTunnelState) error {
	buf := make([]byte, linkPayloadLimit)
	for {
		deadline := time.Now().Add(g.idle)
		if t.conn.SetReadDeadline(deadline) != nil {
			return errTunnelEnded
		}
		if t.refreshWriteDeadline(deadline) != nil {
			return errTunnelEnded
		}
		n, err := t.conn.Read(buf)
		if n > 0 {
			if werr := g.writer.write(frameData, t.id, buf[:n]); werr != nil {
				return werr
			}
		}
		if err != nil {
			return errTunnelEnded
		}
	}
}
