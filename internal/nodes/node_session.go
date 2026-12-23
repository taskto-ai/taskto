package nodes

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

var ErrLinkClosed = errors.New("the link to the gate is closed")

type NodeLink struct {
	writer *linkWriter
	reader linkReader
	limits linkLimits

	mu      sync.Mutex
	up      bool
	seq     uint64
	changed chan struct{}
	done    chan struct{}
	closed  bool
	halted  bool
	stopped chan struct{}
	stream  *nodeStream
	last    uint32
	pending map[uint32]*pendingRequest
	issued  uint32
	sending chan struct{}
	grants  chan struct{}
	waiting []chan struct{}
}

func newNodeLink(conn net.Conn, limits linkLimits) *NodeLink {
	limits = limits.filled()
	return &NodeLink{
		writer:  &linkWriter{conn: conn, limit: limits.write},
		reader:  linkReader{conn: conn, within: limits.frame},
		limits:  limits,
		changed: make(chan struct{}),
		done:    make(chan struct{}),
		stopped: make(chan struct{}),
		sending: make(chan struct{}, 1),
		grants:  make(chan struct{}, 1),
	}
}

func (n *NodeLink) State() (up bool, seq uint64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.up, n.seq
}

func (n *NodeLink) Changed() <-chan struct{} {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.changed
}

func (n *NodeLink) Done() <-chan struct{} { return n.done }

func (n *NodeLink) Stopped() <-chan struct{} { return n.stopped }

func (n *NodeLink) NoGrant() <-chan struct{} { return n.grants }

func (n *NodeLink) WatchNoGrant() <-chan struct{} {
	n.mu.Lock()
	defer n.mu.Unlock()
	watcher := make(chan struct{}, 1)
	n.waiting = append(n.waiting, watcher)
	return watcher
}

func (n *NodeLink) announceNoGrant() {
	n.mu.Lock()
	watchers := append([]chan struct{}{n.grants}, n.waiting...)
	n.mu.Unlock()
	for _, watcher := range watchers {
		select {
		case watcher <- struct{}{}:
		default:
		}
	}
}

func (n *NodeLink) transitionLocked(up bool) {
	n.up = up
	n.seq++
	close(n.changed)
	n.changed = make(chan struct{})
}

func (n *NodeLink) readLoop(handler http.Handler, servers *sync.WaitGroup) error {
	for {
		f, err := n.reader.next()
		if err != nil {
			return err
		}
		switch f.kind {
		case frameOpen:
			if err := n.open(f.id, handler, servers); err != nil {
				return err
			}
		case frameData:
			s, err := n.target(f.id)
			if err != nil {
				return err
			}
			if s != nil {
				s.inbox.push(f.payload)
			}
		case frameClose:
			s, err := n.target(f.id)
			if err != nil {
				return err
			}
			if s != nil {
				s.end(false)
			}
		case frameReply:
			if err := n.answer(f); err != nil {
				return err
			}
		case frameStop:
			if f.id == stopNoGrant {
				n.announceNoGrant()
				continue
			}
			n.halt()
		default:
			return errLinkFrame
		}
	}
}

func (n *NodeLink) open(id uint32, handler http.Handler, servers *sync.WaitGroup) error {
	n.mu.Lock()
	if n.halted || n.stream != nil || id != n.last+1 {
		n.mu.Unlock()
		return errLinkFrame
	}
	n.last = id
	s := newNodeStream(n, id)
	n.stream = s
	n.transitionLocked(true)
	n.mu.Unlock()
	servers.Add(1)
	go func() {
		defer servers.Done()
		_ = serveNodeLink(s.conn, handler)
		<-s.inbox.done
	}()
	return nil
}

func (n *NodeLink) halt() {
	n.mu.Lock()
	first := !n.halted
	n.halted = true
	s := n.stream
	n.mu.Unlock()
	if first {
		n.writer.exclusive(func() {
			n.mu.Lock()
			close(n.stopped)
			n.settleRequestsLocked()
			n.mu.Unlock()
		})
	}
	if s != nil {
		s.end(true)
	}
}

func (n *NodeLink) target(id uint32) (*nodeStream, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stream != nil && n.stream.id == id {
		return n.stream, nil
	}
	if id <= n.last {
		return nil, nil
	}
	return nil, errLinkFrame
}

func (n *NodeLink) streamEnded(s *nodeStream) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stream == s {
		n.stream = nil
		n.transitionLocked(false)
	}
}

func (n *NodeLink) shutdown() {
	n.mu.Lock()
	n.closed = true
	n.settleRequestsLocked()
	s := n.stream
	if s != nil {
		n.stream = nil
		n.transitionLocked(false)
	}
	close(n.done)
	n.mu.Unlock()
	if s != nil {
		s.end(false)
	}
}

type nodeStream struct {
	id      uint32
	link    *NodeLink
	conn    net.Conn
	feed    net.Conn
	inbox   *inbox
	endOnce sync.Once
	ended   atomic.Bool
}

type streamConn struct {
	net.Conn
	s *nodeStream
}

func newNodeStream(link *NodeLink, id uint32) *nodeStream {
	server, feed := net.Pipe()
	s := &nodeStream{id: id, link: link, feed: feed}
	s.conn = &streamConn{Conn: server, s: s}
	s.inbox = startInbox(link.limits.inbox, func(p []byte) error {
		if err := feed.SetWriteDeadline(time.Now().Add(link.limits.write)); err != nil {
			return err
		}
		_, err := feed.Write(p)
		return err
	}, func() { s.end(true) })
	return s
}

func (c *streamConn) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		if c.s.ended.Load() {
			return written, net.ErrClosed
		}
		n := min(len(p), linkPayloadLimit)
		if err := c.s.link.writer.write(frameData, c.s.id, p[:n]); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

func (c *streamConn) Close() error {
	c.s.end(true)
	return nil
}

func (s *nodeStream) end(announce bool) {
	s.endOnce.Do(func() {
		s.ended.Store(true)
		_ = s.conn.(*streamConn).Conn.Close()
		_ = s.feed.Close()
		s.inbox.close()
		s.link.streamEnded(s)
		if announce {
			_ = s.link.writer.write(frameClose, s.id, nil)
		}
	})
}

func serveNodeTunnels(ctx context.Context, link net.Conn, handler http.Handler, hook func(*NodeLink), limits linkLimits) error {
	return serveNodeTunnelsWith(ctx, link, handler, nil, hook, limits)
}

func serveNodeTunnelsWith(ctx context.Context, link net.Conn, handler http.Handler, attach, hook func(*NodeLink), limits linkLimits) error {
	n := newNodeLink(link, limits)
	if attach != nil {
		attach(n)
	}
	var servers sync.WaitGroup
	readEnd := make(chan error, 1)
	go func() { readEnd <- n.readLoop(handler, &servers) }()
	hookEnd := make(chan struct{})
	if hook != nil {
		go func() {
			defer close(hookEnd)
			hook(n)
		}()
	} else {
		close(hookEnd)
	}
	var err error
	select {
	case err = <-readEnd:
	case <-ctx.Done():
		_ = link.Close()
		err = <-readEnd
	}
	_ = link.Close()
	n.shutdown()
	servers.Wait()
	select {
	case <-hookEnd:
	case <-time.After(n.limits.write):
	}
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return errNodeLinkClosed
	}
	return errors.Join(errNodeLinkClosed, err)
}
