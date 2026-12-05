package nodes

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"slices"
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
const maxOpenStamps = 4096
const maxCutoffs = 4096

type Registry struct {
	mu       sync.Mutex
	entries  map[int64]*Reservation
	closed   bool
	lifetime time.Duration
	seq      uint64
	floor    uint64
	open     map[*Stamp]struct{}
	cutUser  map[int64]uint64
	cutNode  map[int64]uint64
}

type Stamp struct {
	registry *Registry
	seq      uint64
}

type Reservation struct {
	registry *Registry
	stamp    *Stamp
	lost     bool
	node     int64
	user     int64
	identity string
	ticket   [sha256.Size]byte
	deadline time.Time
	conn     io.Closer
	client   *http.ClientConn
	home     bool
	claimed  bool
	joined   chan struct{}
	done     chan struct{}
	closing  bool
	revoked  bool
	closeErr error
}

func NewRegistry() *Registry {
	return &Registry{entries: make(map[int64]*Reservation), lifetime: tunnelTicketLifetime,
		open: make(map[*Stamp]struct{}), cutUser: make(map[int64]uint64), cutNode: make(map[int64]uint64)}
}

func (r *Registry) Stamp() *Stamp {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || len(r.open) >= maxOpenStamps {
		return nil
	}
	st := &Stamp{registry: r, seq: r.seq}
	r.open[st] = struct{}{}
	return st
}

func (st *Stamp) Release() {
	if st == nil {
		return
	}
	st.registry.mu.Lock()
	defer st.registry.mu.Unlock()
	st.registry.releaseLocked(st)
}

func (r *Registry) releaseLocked(st *Stamp) {
	if st == nil {
		return
	}
	delete(r.open, st)
	if len(r.open) == 0 {
		clear(r.cutUser)
		clear(r.cutNode)
		return
	}
	oldest := ^uint64(0)
	for open := range r.open {
		oldest = min(oldest, open.seq)
	}
	for _, cuts := range []map[int64]uint64{r.cutUser, r.cutNode} {
		for key, at := range cuts {
			if at <= oldest {
				delete(cuts, key)
			}
		}
	}
}

func (r *Registry) NoteLoss(user int64, nodes ...int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.open) == 0 {
		return
	}
	r.seq++
	if user != 0 {
		r.cutUser[user] = r.seq
	}
	for _, node := range nodes {
		r.cutNode[node] = r.seq
	}
	if len(r.cutUser)+len(r.cutNode) > maxCutoffs {
		clear(r.cutUser)
		clear(r.cutNode)
		r.floor = r.seq
	}
}

func (r *Registry) staleLocked(st *Stamp, node, user int64) bool {
	if st == nil {
		return false
	}
	if _, held := r.open[st]; !held {
		return false
	}
	return r.floor > st.seq || r.cutUser[user] > st.seq || r.cutNode[node] > st.seq
}

func (r *Registry) loseLocked(match func(*Reservation) bool) []*Reservation {
	var out []*Reservation
	for _, e := range r.entries {
		if match(e) {
			e.lost = true
			out = append(out, e)
		}
	}
	return out
}

func (r *Registry) LoseUser(user int64) []*Reservation {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.loseLocked(func(e *Reservation) bool { return e.user == user })
}

func (r *Registry) LoseNodes(nodes []int64) []*Reservation {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.loseLocked(func(e *Reservation) bool { return slices.Contains(nodes, e.node) })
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
	return r.ReserveStamped(node, user, identity, replace, nil)
}

func (r *Registry) ReserveStamped(node, user int64, identity string, replace *Reservation, stamp *Stamp) (*Reservation, string, error) {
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
	if r.staleLocked(stamp, node, user) {
		r.mu.Unlock()
		return nil, "", ErrRefused
	}
	entry := &Reservation{registry: r, stamp: stamp, node: node, user: user, identity: identity, ticket: sha256.Sum256([]byte(ticket)), joined: make(chan struct{}), done: make(chan struct{})}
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
	return online, online && e.home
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
	if r.closed || r.entries[e.node] != e || e.closing || e.lost || e.conn != nil || !time.Now().Before(e.deadline) || r.staleLocked(e.stamp, e.node, e.user) {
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
	return r.entries[e.node] == e && !e.closing && !e.lost && !r.staleLocked(e.stamp, e.node, e.user) && f()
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

func (e *Reservation) SetClient(client *http.ClientConn) bool { return e.setClient(client, false) }

func (e *Reservation) HomeConnection() bool {
	e.registry.mu.Lock()
	defer e.registry.mu.Unlock()
	return e.home
}

func (e *Reservation) setClient(client *http.ClientConn, home bool) bool {
	r := e.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries[e.node] != e || e.closing || e.lost || e.conn == nil || r.staleLocked(e.stamp, e.node, e.user) {
		return false
	}
	e.client = client
	e.home = home
	r.releaseLocked(e.stamp)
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
			r.releaseLocked(e.stamp)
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
	r.releaseLocked(e.stamp)
	if err != nil {
		return err
	}
	delete(r.entries, e.node)
	if replacement != nil {
		if r.closed || e.revoked || r.staleLocked(replacement.stamp, replacement.node, replacement.user) {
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
