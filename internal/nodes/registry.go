package nodes

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
)

const IdentityHeader = "X-Taskto-Identity"

var (
	ErrTunnelBusy       = errors.New("nodes: tunnel busy")
	errNodeRevoked      = errors.New("nodes: removed")
	errNodeAccountOff   = errors.New("nodes: account disabled")
	errNodeNoWorkspaces = errors.New("nodes: no workspace")
)

var errNodeLost = errors.New("nodes: the computer lost its access")

type lossEpochs struct {
	node int64
	user int64
}

func (e lossEpochs) behind(other lossEpochs) bool {
	return e.node < other.node || e.user < other.user
}

type NodeClient struct {
	conn     *http.ClientConn
	identity string
	res      *Reservation
}

func (c *NodeClient) RoundTrip(req *http.Request) (*http.Response, error) {
	if c.res != nil && c.res.isLost() {
		return nil, errNodeLost
	}
	req = req.Clone(req.Context())
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	req.Header.Set(IdentityHeader, c.identity)
	return c.conn.RoundTrip(req)
}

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
	lost     bool
	epochs   lossEpochs
	node     int64
	user     int64
	identity string
	ticket   [sha256.Size]byte
	deadline time.Time
	conn     io.Closer
	client   *http.ClientConn
	traits   nodeTraits
	claimed  bool
	joined   chan struct{}
	done     chan struct{}
	closing  bool
	revoked  bool
	closeErr error
}

func NewRegistry() *Registry {
	return &Registry{entries: make(map[int64]*Reservation), lifetime: tunnelTicketLifetime}
}

func (r *Registry) loseWhere(match func(*Reservation) bool) []*Reservation {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*Reservation
	for _, e := range r.entries {
		if match(e) {
			e.lost = true
			out = append(out, e)
		}
	}
	return out
}

func (e *Reservation) isLost() bool {
	e.registry.mu.Lock()
	defer e.registry.mu.Unlock()
	return e.lost
}

func (r *Registry) Reserve(node, user int64, replace *Reservation) (*Reservation, string, error) {
	return r.ReserveFor(node, user, "", replace)
}

func (r *Registry) ReserveFor(node, user int64, identity string, replace *Reservation) (*Reservation, string, error) {
	return r.reserveAt(node, user, identity, lossEpochs{}, replace)
}

func (r *Registry) reserveAt(node, user int64, identity string, epochs lossEpochs, replace *Reservation) (*Reservation, string, error) {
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
	if old != nil && epochs.behind(old.epochs) {
		r.mu.Unlock()
		return nil, "", ErrRefused
	}
	if old != nil && old.epochs.behind(epochs) {
		replace = old
	}
	if old != replace || (old != nil && old.closing) || (old == nil && len(r.entries) >= maxTunnelReservations) {
		r.mu.Unlock()
		return nil, "", ErrTunnelBusy
	}
	entry := &Reservation{registry: r, epochs: epochs, node: node, user: user, identity: identity, ticket: sha256.Sum256([]byte(ticket)), joined: make(chan struct{}), done: make(chan struct{})}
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

func (r *Registry) ForUser(user int64) []*Reservation {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*Reservation
	for _, e := range r.entries {
		if e.user == user {
			out = append(out, e)
		}
	}
	return out
}

func (r *Registry) Client(user, node int64) *NodeClient {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.entries[node]; e != nil && e.user == user && !e.closing && !e.lost && e.client != nil {
		return &NodeClient{conn: e.client, identity: e.identity, res: e}
	}
	return nil
}

func (r *Registry) HomeRoute(user, node int64) (online, home bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.entries[node]
	online = e != nil && e.user == user && !e.closing && !e.lost && e.client != nil
	return online, online && e.traits.home
}

func (r *Registry) HomeConnection(user, node int64) bool {
	_, home := r.HomeRoute(user, node)
	return home
}

func (r *Registry) CloseNode(node int64) error {
	if e := r.Current(node); e != nil {
		return e.Close()
	}
	return nil
}

func (r *Registry) Claim(node int64, ticket string) *Reservation {
	if len(ticket) != base64.RawURLEncoding.EncodedLen(16) {
		return nil
	}
	hash := sha256.Sum256([]byte(ticket))
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.entries[node]
	if r.closed || entry == nil || entry.closing || entry.ticket != hash || !time.Now().Before(entry.deadline) || entry.conn != nil || entry.claimed {
		return nil
	}
	entry.claimed = true
	return entry
}

func (e *Reservation) Unclaim() {
	e.registry.mu.Lock()
	defer e.registry.mu.Unlock()
	if e.conn == nil {
		e.claimed = false
	}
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
	e.claimed = true
	close(e.joined)
	return true
}

func (e *Reservation) Open() bool {
	return e.whileOpen(func() bool { return true })
}

func (e *Reservation) whileOpen(f func() bool) bool {
	r := e.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[e.node] == e && !e.closing && !e.lost && f()
}

func (e *Reservation) Conn() io.Closer {
	e.registry.mu.Lock()
	defer e.registry.mu.Unlock()
	return e.conn
}

func (e *Reservation) Client() *NodeClient {
	e.registry.mu.Lock()
	defer e.registry.mu.Unlock()
	if e.client == nil || e.lost {
		return nil
	}
	return &NodeClient{conn: e.client, identity: e.identity, res: e}
}

func (e *Reservation) SetClient(client *http.ClientConn) bool {
	return e.setClient(client, nodeTraits{})
}

func (e *Reservation) HomeConnection() bool {
	e.registry.mu.Lock()
	defer e.registry.mu.Unlock()
	return e.traits.home
}

func (e *Reservation) setClient(client *http.ClientConn, traits nodeTraits) bool {
	r := e.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries[e.node] != e || e.closing || e.conn == nil {
		return false
	}
	e.client = client
	e.traits = traits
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
		return err
	}
	delete(r.entries, e.node)
	if replacement != nil {
		if r.closed || (e.revoked && !e.epochs.behind(replacement.epochs)) {
			return ErrRefused
		}
		r.installLocked(replacement)
	}
	return nil
}

func (e *Reservation) Close() error { return e.finish(true) }

func (e *Reservation) Release() error { return e.finish(false) }

func (e *Reservation) finish(revoke bool) error {
	r := e.registry
	r.mu.Lock()
	if r.entries[e.node] != e {
		r.mu.Unlock()
		return nil
	}
	if revoke {
		e.revoked = true
	}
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
