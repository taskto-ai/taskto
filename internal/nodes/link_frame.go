package nodes

import (
	"cmp"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	frameOpen byte = iota + 1
	frameData
	frameClose
	frameRequest
	frameReply
	frameStop

	requestSlots     = 4
	requestBodyLimit = tunnelFrameLimit - 1
	frameHeaderLen   = 9
	linkPayloadLimit = tunnelFrameLimit
	linkWriteLimit   = tunnelIdleLimit
	linkFrameWithin  = 20 * time.Second
	linkInboxLimit   = 2 << 20
)

const (
	stopRevoked uint32 = 1
	stopNoGrant uint32 = 2
)

const (
	statusOK byte = iota + 1
	statusUnsupported
	statusFailed
	statusBusy
)

var errLinkFrame = errors.New("the link carried a frame the rules refuse")

type linkFrame struct {
	kind    byte
	id      uint32
	payload []byte
}

type linkLimits struct {
	write time.Duration
	frame time.Duration
	inbox int
}

func (l linkLimits) filled() linkLimits {
	return linkLimits{write: cmp.Or(l.write, linkWriteLimit), frame: cmp.Or(l.frame, linkFrameWithin), inbox: cmp.Or(l.inbox, linkInboxLimit)}
}

func checkFrameShape(kind byte, id uint32, length int) error {
	if id == 0 || (kind == frameStop && id != stopRevoked && id != stopNoGrant) {
		return errLinkFrame
	}
	switch kind {
	case frameOpen, frameClose, frameStop:
		if length != 0 {
			return errLinkFrame
		}
	case frameData, frameRequest, frameReply:
		if length < 1 || length > linkPayloadLimit {
			return errLinkFrame
		}
	default:
		return errLinkFrame
	}
	return nil
}

type linkReader struct {
	conn   net.Conn
	within time.Duration
}

func (r linkReader) next() (linkFrame, error) {
	var head [frameHeaderLen]byte
	if _, err := io.ReadFull(r.conn, head[:1]); err != nil {
		return linkFrame{}, err
	}
	if err := r.conn.SetReadDeadline(time.Now().Add(r.within)); err != nil {
		return linkFrame{}, err
	}
	if _, err := io.ReadFull(r.conn, head[1:]); err != nil {
		return linkFrame{}, err
	}
	length := binary.BigEndian.Uint32(head[5:])
	frame := linkFrame{kind: head[0], id: binary.BigEndian.Uint32(head[1:5])}
	if err := checkFrameShape(frame.kind, frame.id, int(length)); err != nil {
		return linkFrame{}, err
	}
	frame.payload = make([]byte, length)
	if _, err := io.ReadFull(r.conn, frame.payload); err != nil {
		return linkFrame{}, err
	}
	return frame, r.conn.SetReadDeadline(time.Time{})
}

var writePauseForTest atomic.Pointer[func(kind byte)]

type linkWriter struct {
	conn   net.Conn
	limit  time.Duration
	mu     sync.Mutex
	err    error
	pinned bool

	refused atomic.Bool
}

func (w *linkWriter) refuse() { w.refused.Store(true) }

func (w *linkWriter) exclusive(f func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f()
}

func (w *linkWriter) writePin(buf []byte) error { return w.send(buf, true, nil) }

func (w *linkWriter) admitsRequests() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.pinned {
		w.refused.Store(true)
	}
	return w.pinned
}

func (w *linkWriter) write(kind byte, id uint32, payload []byte) error {
	return w.writeStarting(kind, id, payload, nil)
}

func (w *linkWriter) writeStarting(kind byte, id uint32, payload []byte, started func() error) error {
	if len(payload) > linkPayloadLimit {
		return errLinkFrame
	}
	buf := make([]byte, frameHeaderLen+len(payload))
	buf[0] = kind
	binary.BigEndian.PutUint32(buf[1:5], id)
	binary.BigEndian.PutUint32(buf[5:9], uint32(int64(len(payload))&math.MaxUint32))
	copy(buf[frameHeaderLen:], payload)
	return w.send(buf, false, started)
}

func (w *linkWriter) send(buf []byte, pin bool, started func() error) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return w.err
	}
	if w.refused.Load() {
		return net.ErrClosed
	}
	if started != nil {
		if err := started(); err != nil {
			return err
		}
	}
	if pause := writePauseForTest.Load(); pause != nil {
		(*pause)(buf[0])
	}
	err := w.conn.SetWriteDeadline(time.Now().Add(w.limit))
	if err == nil {
		_, err = w.conn.Write(buf)
	}
	if err == nil {
		err = w.conn.SetWriteDeadline(time.Time{})
	}
	if err == nil && pin {
		w.pinned = true
	}
	if err != nil {
		w.err = err
		_ = w.conn.Close()
	}
	return err
}

type inbox struct {
	mu     sync.Mutex
	queue  [][]byte
	size   int
	limit  int
	over   bool
	closed bool
	wake   chan struct{}
	done   chan struct{}
}

func startInbox(limit int, deliver func([]byte) error, fail func()) *inbox {
	b := &inbox{limit: limit, wake: make(chan struct{}, 1), done: make(chan struct{})}
	go b.run(deliver, fail)
	return b
}

func (b *inbox) push(p []byte) {
	b.mu.Lock()
	if b.closed || b.over {
		b.mu.Unlock()
		return
	}
	if b.size+len(p) > b.limit {
		b.over = true
		b.queue, b.size = nil, 0
	} else {
		b.queue = append(b.queue, p)
		b.size += len(p)
	}
	b.mu.Unlock()
	b.signal()
}

func (b *inbox) close() {
	b.mu.Lock()
	b.closed = true
	b.queue, b.size = nil, 0
	b.mu.Unlock()
	b.signal()
}

func (b *inbox) signal() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

func (b *inbox) next() (p []byte, over, closed bool) {
	for {
		b.mu.Lock()
		over, closed = b.over, b.closed
		if len(b.queue) > 0 {
			p, b.queue[0] = b.queue[0], nil
			b.queue = b.queue[1:]
		}
		b.mu.Unlock()
		if p != nil || over || closed {
			return p, over, closed
		}
		<-b.wake
	}
}

func (b *inbox) delivered(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.size = max(0, b.size-n)
}

func (b *inbox) run(deliver func([]byte) error, fail func()) {
	defer close(b.done)
	for {
		p, over, closed := b.next()
		if closed {
			return
		}
		if over || deliver(p) != nil {
			fail()
			return
		}
		b.delivered(len(p))
	}
}
