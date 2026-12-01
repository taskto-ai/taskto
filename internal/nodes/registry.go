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
	closing  bool
	revoked  bool
	closeErr error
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
	if old != replace || (old != nil && old.closing) || (old == nil && len(r.entries) >= maxTunnelReservations) {
		r.mu.Unlock()
		return nil, "", ErrTunnelBusy
	}
	entry := &Reservation{registry: r, node: node, ticket: sha256.Sum256([]byte(ticket)), done: make(chan struct{})}
	if old == nil {
		r.installLocked(entry)
		r.mu.Unlock()
	} else {
		old.closing = true
		r.mu.Unlock()
		if err := old.end(entry); err != nil {
			return nil, "", err
		}
	}
	return entry, ticket, nil
}

func (r *Registry) installLocked(entry *Reservation) {
	entry.deadline = time.Now().Add(r.lifetime)
	r.entries[entry.node] = entry
	go entry.expire()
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
	if r.closed || entry == nil || entry.closing || entry.ticket != hash || !time.Now().Before(entry.deadline) || entry.conn != nil {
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
	if r.closed || r.entries[e.node] != e || e.closing || e.conn != nil || !time.Now().Before(e.deadline) {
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
		if r.entries[e.node] == e && !e.closing && e.conn == nil {
			delete(r.entries, e.node)
			close(e.done)
		}
		r.mu.Unlock()
	case <-e.done:
	}
}

// end keeps the old slot unavailable until transport shutdown is complete.
func (e *Reservation) end(replacement *Reservation) error {
	var err error
	if e.conn != nil {
		err = e.conn.Close()
	}
	r := e.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	e.closeErr = err
	close(e.done)
	if err != nil {
		// A failed close does not prove the transport is gone.
		return err
	}
	delete(r.entries, e.node)
	if replacement != nil {
		if r.closed || e.revoked {
			return ErrRefused
		}
		r.installLocked(replacement)
	}
	return nil
}

func (e *Reservation) Close() error {
	r := e.registry
	r.mu.Lock()
	if r.entries[e.node] != e {
		r.mu.Unlock()
		return nil
	}
	e.revoked = true
	if e.closing {
		r.mu.Unlock()
		<-e.done
		return e.closeErr
	}
	e.closing = true
	r.mu.Unlock()
	return e.end(nil)
}

func (r *Registry) Close() error {
	r.mu.Lock()
	r.closed = true
	entries := make([]*Reservation, 0, len(r.entries))
	for _, entry := range r.entries {
		entries = append(entries, entry)
	}
	r.mu.Unlock()
	errs := make(chan error, len(entries))
	for _, entry := range entries {
		go func() { errs <- entry.Close() }()
	}
	var err error
	for range entries {
		err = errors.Join(err, <-errs)
	}
	return err
}
