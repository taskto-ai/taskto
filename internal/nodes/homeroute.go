package nodes

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	homeGrantLife        = 24 * time.Hour
	homeMaxGrants        = 1024
	homeMaxUserStreams   = 32
	homePrefaceSlots     = 64
	homePrefaceUserSlots = 8
	homePrefaceWait      = 5 * time.Second
	homeOpenWait         = 20 * time.Second
	homeRecheck          = 5 * time.Second
	homeRowWait          = 5 * time.Second
	homeStatusWait       = 5 * time.Second
)

const (
	homeStatusOK      byte = 0
	homeStatusOff     byte = 1
	homeStatusOffline byte = 2
	homeStatusRefused byte = 3
	homeStatusBusy    byte = 4
	homeStatusFailed  byte = 5
)

type HomeGrant struct {
	Secret      []byte
	Fingerprint [sha256.Size]byte
	Expires     time.Time
}

type homeGrantCounters struct {
	streams, toNode, fromNode atomic.Uint64
}

type homeGrant struct {
	user, node int64
	uid        uint32
	hash       [sha256.Size]byte
	expires    time.Time
	epochs     lossEpochs
	timer      homeTimer
	streams    map[*homeSession]struct{}
	ended      bool
	stopped    chan struct{}
	drained    chan struct{}
	counters   homeGrantCounters
}

type homeRoute struct {
	mu        sync.Mutex
	clock     homeClock
	grants    map[[sha256.Size]byte]*homeGrant
	byUser    map[int64]*homeGrant
	retiring  map[*homeGrant]struct{}
	open      map[int64]int
	issuing   map[[2]int64]int
	epoch     uint64
	listeners map[net.Listener]struct{}
	pending   map[net.Conn]struct{}
	closed    bool
	prefaces  int
	perUID    map[uint32]int
	idle      time.Duration
	recheck   time.Duration
	rowWait   time.Duration
	openWait  time.Duration
	preface   time.Duration
	peerUID   func(net.Conn) (uint32, error)
	row       func(ctx context.Context, node, user int64) (string, lossEpochs, error)
}

func newHomeRoute() *homeRoute {
	return &homeRoute{
		clock:     realHomeClock(),
		grants:    make(map[[sha256.Size]byte]*homeGrant),
		byUser:    make(map[int64]*homeGrant),
		retiring:  make(map[*homeGrant]struct{}),
		open:      make(map[int64]int),
		issuing:   make(map[[2]int64]int),
		listeners: make(map[net.Listener]struct{}),
		pending:   make(map[net.Conn]struct{}),
		perUID:    make(map[uint32]int),
		idle:      homeIdleTimeout,
		recheck:   homeRecheck,
		rowWait:   homeRowWait,
		openWait:  homeOpenWait,
		preface:   homePrefaceWait,
		peerUID:   homePeerUID,
	}
}

func (s *Service) homeRow(ctx context.Context, node, user int64) (string, lossEpochs, error) {
	if s.home.row != nil {
		return s.home.row(ctx, node, user)
	}
	var identity string
	var epochs lossEpochs
	err := s.db.QueryRowContext(ctx, `SELECT identity, loss_epoch, `+userLossEpoch+` FROM nodes WHERE id=? AND user_id=? AND `+nodeLive, node, user).Scan(&identity, &epochs.node, &epochs.user)
	if errors.Is(err, sql.ErrNoRows) {
		return "", lossEpochs{}, ErrRefused
	}
	return identity, epochs, err
}

func (s *Service) boundedHomeRow(ctx context.Context, node, user int64) (string, lossEpochs, error) {
	ctx, cancel := context.WithTimeout(ctx, s.home.rowWait)
	defer cancel()
	return s.homeRow(ctx, node, user)
}

func (s *Service) boundedHomeRowAt(ctx context.Context, node, user int64, epochs lossEpochs) (string, error) {
	identity, current, err := s.boundedHomeRow(ctx, node, user)
	if err != nil {
		return "", err
	}
	if current != epochs {
		return "", ErrRefused
	}
	return identity, nil
}

func (s *Service) HomeGrant(ctx context.Context, user, node int64, uid uint32) (HomeGrant, error) {
	return s.issueHome(ctx, user, node, uid, false)
}

func (s *Service) HomeRenew(ctx context.Context, user, node int64, uid uint32) (HomeGrant, error) {
	return s.issueHome(ctx, user, node, uid, true)
}

func (s *Service) issueHome(ctx context.Context, user, node int64, uid uint32, renew bool) (HomeGrant, error) {
	if uid == 0 || user <= 0 || node <= 0 || !s.admit() {
		return HomeGrant{}, ErrRefused
	}
	defer s.work.Done()
	m := s.home
	key := [2]int64{user, node}
	m.mu.Lock()
	epoch := m.epoch
	m.issuing[key]++
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		if m.issuing[key]--; m.issuing[key] == 0 {
			delete(m.issuing, key)
		}
		m.mu.Unlock()
	}()
	_, epochs, err := s.boundedHomeRow(ctx, node, user)
	if err != nil {
		return HomeGrant{}, err
	}
	s.at("home-issue-row-read")
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return HomeGrant{}, err
	}
	m.mu.Lock()
	if m.closed || m.epoch != epoch {
		m.mu.Unlock()
		return HomeGrant{}, ErrRefused
	}
	now := m.clock.now()
	cur := m.byUser[user]
	if cur != nil && !renew && cur.node == node && cur.uid == uid && now.Before(cur.expires) && cur.epochs == epochs {
		out := HomeGrant{Fingerprint: cur.hash, Expires: cur.expires}
		m.mu.Unlock()
		if _, err := s.boundedHomeRowAt(ctx, node, user, epochs); err != nil {
			return HomeGrant{}, err
		}
		return out, nil
	}
	if cur == nil && len(m.grants) >= homeMaxGrants {
		m.mu.Unlock()
		return HomeGrant{}, ErrRefused
	}
	var old []*homeSession
	if cur != nil {
		old = m.endLocked(cur)
	}
	var earlier []*homeGrant
	for p := range m.retiring {
		if p.user == user && (renew || cur != nil) {
			earlier = append(earlier, p)
		}
	}
	g := &homeGrant{
		user: user, node: node, uid: uid, hash: sha256.Sum256(secret[:]), expires: now.Add(homeGrantLife), epochs: epochs,
		streams: make(map[*homeSession]struct{}), stopped: make(chan struct{}), drained: make(chan struct{}),
	}
	m.grants[g.hash] = g
	m.byUser[user] = g
	g.timer = m.clock.afterFunc(homeGrantLife, func() { s.expireHome(g) })
	s.work.Add(1)
	go s.watchHome(context.WithoutCancel(ctx), g)
	out := HomeGrant{Secret: secret[:], Fingerprint: g.hash, Expires: g.expires}
	m.mu.Unlock()
	abortAll(old)
	for _, p := range earlier {
		<-p.drained
	}
	m.mu.Lock()
	ended := g.ended
	m.mu.Unlock()
	if ended {
		return HomeGrant{}, ErrRefused
	}
	if _, err := s.boundedHomeRowAt(ctx, node, user, epochs); err != nil {
		m.retire(g)
		return HomeGrant{}, err
	}
	return out, nil
}

func (s *Service) expireHome(g *homeGrant) {
	s.home.retire(g)
	<-g.drained
}

func (s *Service) watchHome(ctx context.Context, g *homeGrant) {
	defer s.work.Done()
	m := s.home
	tick := time.NewTicker(m.recheck)
	defer tick.Stop()
	for {
		select {
		case <-g.stopped:
			return
		case <-tick.C:
		}
		if len(m.streamsOf(g)) == 0 {
			continue
		}
		_, err := s.boundedHomeRowAt(ctx, g.node, g.user, g.epochs)
		switch {
		case errors.Is(err, ErrRefused):
			m.retire(g)
			return
		case err != nil:
			abortAll(m.streamsOf(g))
		}
	}
}

func (m *homeRoute) streamsOf(g *homeGrant) []*homeSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*homeSession, 0, len(g.streams))
	for st := range g.streams {
		out = append(out, st)
	}
	return out
}

func abortAll(streams []*homeSession) {
	for _, st := range streams {
		st.abort()
	}
}

func (m *homeRoute) endLocked(g *homeGrant) []*homeSession {
	if g.ended {
		return nil
	}
	streams := make([]*homeSession, 0, len(g.streams))
	for st := range g.streams {
		st.mu.Lock()
		st.aborted = true
		st.mu.Unlock()
		streams = append(streams, st)
	}
	g.ended = true
	delete(m.grants, g.hash)
	delete(m.byUser, g.user)
	if g.timer != nil {
		g.timer.Stop()
	}
	close(g.stopped)
	m.retiring[g] = struct{}{}
	if len(streams) == 0 {
		m.drainedLocked(g)
	}
	return streams
}

func (m *homeRoute) drainedLocked(g *homeGrant) {
	delete(m.retiring, g)
	close(g.drained)
}

func (m *homeRoute) retire(g *homeGrant) {
	m.mu.Lock()
	m.epoch++
	streams := m.endLocked(g)
	m.mu.Unlock()
	abortAll(streams)
}

func (m *homeRoute) revoke(match func(*homeGrant) bool) {
	m.mu.Lock()
	m.epoch++
	var found []*homeGrant
	var streams []*homeSession
	for g := range m.retiring {
		if match(g) {
			found = append(found, g)
		}
	}
	for _, g := range m.grants {
		if match(g) {
			found = append(found, g)
			streams = append(streams, m.endLocked(g)...)
		}
	}
	m.mu.Unlock()
	abortAll(streams)
	for _, g := range found {
		<-g.drained
	}
}

func (m *homeRoute) shutdown() {
	m.mu.Lock()
	m.closed = true
	listeners := make([]net.Listener, 0, len(m.listeners))
	for ln := range m.listeners {
		listeners = append(listeners, ln)
	}
	waiting := make([]net.Conn, 0, len(m.pending))
	for conn := range m.pending {
		waiting = append(waiting, conn)
	}
	m.mu.Unlock()
	for _, ln := range listeners {
		_ = ln.Close()
	}
	for _, conn := range waiting {
		_ = conn.Close()
	}
	m.revoke(func(*homeGrant) bool { return true })
}

func (s *Service) RevokeHome(user int64) {
	s.home.revoke(func(g *homeGrant) bool { return g.user == user })
}

func (s *Service) revokeHomeNode(user, node int64) {
	s.home.revoke(func(g *homeGrant) bool { return g.user == user && g.node == node })
}

func (m *homeRoute) nodeOf(user int64) (int64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g := m.byUser[user]
	if g == nil {
		return 0, false
	}
	return g.node, true
}

type homeTarget struct {
	node   int64
	epochs lossEpochs
	grant  *homeGrant
}

func (m *homeRoute) targetsOf(user int64) []homeTarget {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []homeTarget
	if g := m.byUser[user]; g != nil {
		out = append(out, homeTarget{node: g.node, epochs: g.epochs, grant: g})
	}
	for key := range m.issuing {
		if key[0] == user && (len(out) == 0 || out[0].node != key[1]) {
			out = append(out, homeTarget{node: key[1]})
		}
	}
	return out
}

func (m *homeRoute) revokeGrant(g *homeGrant) {
	m.mu.Lock()
	m.epoch++
	var streams []*homeSession
	if m.byUser[g.user] == g {
		streams = m.endLocked(g)
	}
	m.mu.Unlock()
	abortAll(streams)
	<-g.drained
}

func (m *homeRoute) refuseIssuing() {
	m.mu.Lock()
	m.epoch++
	m.mu.Unlock()
}
