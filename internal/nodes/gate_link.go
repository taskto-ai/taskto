package nodes

import (
	"context"
	"errors"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

var (
	errLinkTunnelNumbers  = errors.New("the link has no tunnel numbers left")
	errGateAccountChanged = errors.New("the pairing record names another account than the one pinned")
)

type gateTunnelState struct {
	id         uint32
	conn       net.Conn
	inbox      *inbox
	nodeClosed atomic.Bool
	writing    atomic.Bool
}

type gateLink struct {
	writer *linkWriter
	reader linkReader
	idle   time.Duration
	inbox  int

	mu      sync.Mutex
	current *gateTunnelState
	last    uint32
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

func (g *gateLink) sendPin(account cliowner.Account) error {
	return g.writer.writeRaw(encodePinFrame(account))
}

func (g *gateLink) readLoop() error {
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
				_ = t.conn.Close()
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
		t.writing.Store(true)
		defer t.writing.Store(false)
		_, err := tunnel.Write(p)
		return err
	}, func() { _ = tunnel.Close() })
	_ = tunnel.SetWriteDeadline(time.Now().Add(g.idle))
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
	stop := context.AfterFunc(ctx, func() { _ = tunnel.Close() })
	linkErr := g.writer.write(frameOpen, t.id, nil)
	if linkErr == nil {
		linkErr = g.pump(t)
	}
	if errors.Is(linkErr, errTunnelEnded) {
		linkErr = nil
	}
	lived := now().Sub(started)
	stop()
	_ = tunnel.Close()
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
		if !t.writing.Load() && t.conn.SetWriteDeadline(deadline) != nil {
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
