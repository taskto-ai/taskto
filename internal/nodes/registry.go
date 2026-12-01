package nodes

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"sync"
	"time"
)

var ErrTunnelBusy = errors.New("nodes: tunnel busy")

const tunnelTicketLifetime = 30 * time.Second
const maxTunnelReservations = 1024

type Registry struct {
	mu       sync.Mutex
	entries  map[int64]*Reservation
	closed   bool
	lifetime time.Duration
}

type Reservation struct {
	registry *Registry
	node     int64
	ticket   [sha256.Size]byte
	deadline time.Time
	conn     io.Closer
	done     chan struct{}
}

func NewRegistry() *Registry {
	return &Registry{entries: make(map[int64]*Reservation), lifetime: tunnelTicketLifetime}
}

func (r *Registry) Reserve(node int64, replace *Reservation) (*Reservation, string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, "", err
	}
	ticket := base64.RawURLEncoding.EncodeToString(raw[:])
	r.mu.Lock()
	if r.closed || node <= 0 {
		r.mu.Unlock()
		return nil, "", ErrRefused
	}
	old := r.entries[node]
	if old != replace || (old == nil && len(r.entries) >= maxTunnelReservations) {
		r.mu.Unlock()
		return nil, "", ErrTunnelBusy
	}
	entry := &Reservation{registry: r, node: node, ticket: sha256.Sum256([]byte(ticket)), deadline: time.Now().Add(r.lifetime), done: make(chan struct{})}
	r.entries[node] = entry
	var conn io.Closer
	if old != nil {
		conn = old.endLocked()
	}
	r.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	go entry.expire()
	return entry, ticket, nil
}

func (r *Registry) Current(node int64) *Reservation {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[node]
}

func (r *Registry) Match(node int64, ticket string) *Reservation {
	if len(ticket) != base64.RawURLEncoding.EncodedLen(16) {
		return nil
	}
	hash := sha256.Sum256([]byte(ticket))
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.entries[node]
	if entry == nil || entry.ticket != hash || !time.Now().Before(entry.deadline) || entry.conn != nil {
		return nil
	}
	return entry
}

func (e *Reservation) Join(conn io.Closer) bool {
	if conn == nil {
		return false
	}
	r := e.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries[e.node] != e || e.conn != nil || !time.Now().Before(e.deadline) {
		return false
	}
	e.conn = conn
	return true
}

func (e *Reservation) expire() {
	timer := time.NewTimer(time.Until(e.deadline))
	defer timer.Stop()
	select {
	case <-timer.C:
		r := e.registry
		r.mu.Lock()
		if r.entries[e.node] == e && e.conn == nil {
			delete(r.entries, e.node)
			e.endLocked()
		}
		r.mu.Unlock()
	case <-e.done:
	}
}

func (e *Reservation) endLocked() io.Closer {
	close(e.done)
	return e.conn
}

func (e *Reservation) Close() {
	r := e.registry
	r.mu.Lock()
	if r.entries[e.node] != e {
		r.mu.Unlock()
		return
	}
	delete(r.entries, e.node)
	conn := e.endLocked()
	r.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

func (r *Registry) Close() {
	r.mu.Lock()
	r.closed = true
	var conns []io.Closer
	for node, entry := range r.entries {
		delete(r.entries, node)
		if conn := entry.endLocked(); conn != nil {
			conns = append(conns, conn)
		}
	}
	r.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
}
