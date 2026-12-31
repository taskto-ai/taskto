package nodes

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"taskto.ai/taskto/internal/drain"
)

const (
	homeMagic      = "TTHR"
	homeVersion    = 1
	homeHeadLength = 4 + 1 + 32 + 2 + 1
)

type homeSession struct {
	g      *homeGrant
	ctx    context.Context
	cancel context.CancelFunc
	conn   net.Conn
	pr     *io.PipeReader
	pw     *io.PipeWriter

	openCancel context.CancelFunc
	mu         sync.Mutex
	aborted    bool
	body       io.ReadCloser
}

func (st *homeSession) abort() {
	st.mu.Lock()
	st.aborted = true
	body := st.body
	st.mu.Unlock()
	st.cancel()
	_ = st.pw.Close()
	_ = st.pr.Close()
	if body != nil {
		_ = body.Close()
	}
	_ = st.conn.Close()
}

func (st *homeSession) announce(res *Reservation) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	code := homeStatusOff
	if !st.aborted {
		code = homeStatusOffline
		if res.whileOpen(func() bool { return homeReply(st.conn, homeStatusOK) }) {
			return true
		}
	}
	homeReply(st.conn, code)
	return false
}

func (st *homeSession) isAborted() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.aborted
}

func (st *homeSession) attach(body io.ReadCloser) bool {
	st.mu.Lock()
	if st.aborted {
		st.mu.Unlock()
		_ = body.Close()
		return false
	}
	st.body = body
	st.mu.Unlock()
	return true
}

func readHomePreface(conn net.Conn) ([sha256.Size]byte, string, bool) {
	var head [homeHeadLength]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil || string(head[:4]) != homeMagic || head[4] != homeVersion {
		return [sha256.Size]byte{}, "", false
	}
	port := binary.BigEndian.Uint16(head[37:39])
	hostLength := int(head[39])
	if hostLength == 0 || hostLength > homeMaxHostLength {
		return [sha256.Size]byte{}, "", false
	}
	host := make([]byte, hostLength)
	if _, err := io.ReadFull(conn, host); err != nil {
		return [sha256.Size]byte{}, "", false
	}
	target := net.JoinHostPort(string(host), strconv.Itoa(int(port)))
	if _, _, ok := parseHomeTarget(target); !ok {
		return [sha256.Size]byte{}, "", false
	}
	return sha256.Sum256(head[5:37]), target, true
}

func (m *homeRoute) takePreface(uid uint32) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.prefaces >= homePrefaceSlots || m.perUID[uid] >= homePrefaceUserSlots {
		return false
	}
	m.prefaces++
	m.perUID[uid]++
	return true
}

func (m *homeRoute) holdPending(conn net.Conn) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false
	}
	m.pending[conn] = struct{}{}
	return true
}

func (m *homeRoute) dropPending(conn net.Conn) {
	m.mu.Lock()
	delete(m.pending, conn)
	m.mu.Unlock()
}

func (m *homeRoute) givePreface(uid uint32) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.prefaces--
	if m.perUID[uid]--; m.perUID[uid] <= 0 {
		delete(m.perUID, uid)
	}
}

func (m *homeRoute) enroll(ctx context.Context, hash [sha256.Size]byte, uid uint32, conn net.Conn) (*homeSession, byte) {
	m.mu.Lock()
	g := m.grants[hash]
	if m.closed || g == nil || g.uid != uid {
		m.mu.Unlock()
		return nil, homeStatusOff
	}
	if !m.clock.now().Before(g.expires) {
		streams := m.endLocked(g)
		m.epoch++
		m.mu.Unlock()
		abortAll(streams)
		return nil, homeStatusOff
	}
	if m.open[g.user] >= homeMaxUserStreams {
		m.mu.Unlock()
		return nil, homeStatusBusy
	}
	sctx, cancel := context.WithCancel(ctx)
	pr, pw := io.Pipe()
	st := &homeSession{g: g, ctx: sctx, cancel: cancel, conn: conn, pr: pr, pw: pw}
	g.streams[st] = struct{}{}
	m.open[g.user]++
	g.counters.streams.Add(1)
	m.mu.Unlock()
	context.AfterFunc(sctx, st.abort)
	return st, homeStatusOK
}

func (m *homeRoute) leave(st *homeSession) {
	st.abort()
	m.mu.Lock()
	defer m.mu.Unlock()
	g := st.g
	if _, ok := g.streams[st]; !ok {
		return
	}
	delete(g.streams, st)
	if m.open[g.user]--; m.open[g.user] <= 0 {
		delete(m.open, g.user)
	}
	if g.ended && len(g.streams) == 0 {
		m.drainedLocked(g)
	}
}

func (s *Service) ServeHome(ln net.Listener, inflight *drain.Tracker) error {
	m := s.home
	ctx, leave, ok := inflight.Enter()
	if !ok {
		_ = ln.Close()
		return ErrRefused
	}
	defer leave()
	if !s.admit() {
		_ = ln.Close()
		return ErrRefused
	}
	defer s.work.Done()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = ln.Close()
		return ErrRefused
	}
	m.listeners[ln] = struct{}{}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.listeners, ln)
		m.mu.Unlock()
	}()
	defer context.AfterFunc(ctx, func() { _ = ln.Close() })()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		s.startHomeConn(inflight, conn)
	}
}

func (s *Service) startHomeConn(inflight *drain.Tracker, conn net.Conn) {
	m := s.home
	uid, err := m.peerUID(conn)
	if err != nil || !m.takePreface(uid) {
		_ = conn.Close()
		return
	}
	var once sync.Once
	give := func() {
		once.Do(func() {
			m.givePreface(uid)
			m.dropPending(conn)
		})
	}
	if !m.holdPending(conn) {
		give()
		_ = conn.Close()
		return
	}
	cctx, leave, ok := inflight.Enter()
	if !ok || !s.admit() {
		if ok {
			leave()
		}
		give()
		_ = conn.Close()
		return
	}
	go func() {
		defer leave()
		defer s.work.Done()
		defer give()
		s.serveHomeConn(cctx, conn, uid, give)
	}()
}

func homeReply(conn net.Conn, status byte) bool {
	_ = conn.SetWriteDeadline(time.Now().Add(homeStatusWait))
	_, err := conn.Write([]byte{status})
	if status != homeStatusOK {
		_ = conn.Close()
	}
	return err == nil
}

func (s *Service) serveHomeConn(ctx context.Context, conn net.Conn, uid uint32, give func()) {
	m := s.home
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	_ = conn.SetReadDeadline(time.Now().Add(m.preface))
	s.at("home-preface-start")
	hash, target, ok := readHomePreface(conn)
	if !ok {
		homeReply(conn, homeStatusOff)
		return
	}
	s.at("home-preface-read")
	st, status := m.enroll(ctx, hash, uid, conn)
	if st == nil {
		homeReply(conn, status)
		return
	}
	defer m.leave(st)
	give()
	if host, port, err := net.SplitHostPort(target); err != nil || s.own.Covers(host, port) {
		homeReply(conn, homeStatusRefused)
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	s.at("home-registered")
	identity, err := s.boundedHomeRowAt(st.ctx, st.g.node, st.g.user, st.g.epochs)
	switch {
	case errors.Is(err, ErrRefused):
		m.mu.Lock()
		m.epoch++
		streams := m.endLocked(st.g)
		m.mu.Unlock()
		homeReply(conn, homeStatusOff)
		abortAll(streams)
		return
	case err != nil:
		homeReply(conn, homeStatusFailed)
		return
	}
	s.at("home-row-checked")
	res, client := s.homeTunnel(st.g.node)
	if res == nil {
		homeReply(conn, homeStatusOffline)
		return
	}
	if res.epochs != st.g.epochs {
		homeReply(conn, homeStatusOff)
		return
	}
	if !res.HomeConnection() {
		homeReply(conn, homeStatusFailed)
		return
	}
	s.at("home-tunnel-taken")
	body, code := s.openHome(st, res, client, target, identity)
	if body == nil {
		homeReply(conn, code)
		return
	}
	s.at("home-opened")
	if !st.announce(res) {
		return
	}
	s.relayHome(st, res, body)
}

type homeRoundTripper interface {
	RoundTrip(*http.Request) (*http.Response, error)
}

func (s *Service) homeTunnel(node int64) (*Reservation, homeRoundTripper) {
	res := s.reg.Current(node)
	if res == nil || !res.Open() {
		return nil, nil
	}
	cc := res.Client()
	if cc == nil {
		return nil, nil
	}
	return res, cc
}

func (s *Service) openHome(st *homeSession, res *Reservation, client homeRoundTripper, target, identity string) (io.ReadCloser, byte) {
	reqCtx, reqCancel := context.WithCancel(st.ctx)
	st.openCancel = reqCancel
	req, err := http.NewRequestWithContext(reqCtx, http.MethodConnect, "http://"+target, st.pr)
	if err != nil {
		return nil, homeStatusFailed
	}
	req.Header.Set(homeIdentityHeader, identity)
	timer := time.AfterFunc(s.home.openWait, func() {
		reqCancel()
		_ = st.pr.Close()
	})
	resp, err := client.RoundTrip(req)
	if !timer.Stop() {
		if err == nil {
			_ = resp.Body.Close()
		}
		return nil, homeStatusFailed
	}
	if err != nil {
		if !res.Open() {
			return nil, homeStatusOffline
		}
		return nil, homeStatusFailed
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusForbidden:
			return nil, homeStatusRefused
		case http.StatusServiceUnavailable:
			return nil, homeStatusBusy
		}
		return nil, homeStatusFailed
	}
	if !st.attach(resp.Body) {
		return nil, homeStatusOff
	}
	return resp.Body, homeStatusOK
}

func (s *Service) relayHome(st *homeSession, res *Reservation, body io.ReadCloser) {
	m := s.home
	conn := st.conn
	timer := m.clock.afterFunc(m.idle, st.abort)
	defer timer.Stop()
	touch := func() { timer.Reset(m.idle) }
	var join sync.WaitGroup
	join.Add(2)
	go func() {
		defer join.Done()
		select {
		case <-res.done:
			st.abort()
		case <-st.ctx.Done():
		}
	}()
	go func() {
		defer join.Done()
		buf := make([]byte, homeCopyBuffer)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				if _, werr := st.pw.Write(buf[:n]); werr != nil {
					return
				}
				st.g.counters.toNode.Add(uint64(n))
				touch()
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					_ = st.pw.Close()
				} else {
					st.abort()
				}
				return
			}
		}
	}()
	buf := make([]byte, homeCopyBuffer)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			_ = conn.SetWriteDeadline(time.Now().Add(m.idle))
			if _, werr := conn.Write(buf[:n]); werr != nil {
				break
			}
			st.g.counters.fromNode.Add(uint64(n))
			touch()
		}
		if err != nil {
			if half, ok := conn.(interface{ CloseWrite() error }); ok && !st.isAborted() {
				_ = half.CloseWrite()
			}
			break
		}
	}
	st.abort()
	join.Wait()
}
