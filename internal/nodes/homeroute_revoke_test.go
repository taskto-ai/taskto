package nodes

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type routedStream struct {
	browser net.Conn
	origin  net.Conn
}

func (e *homeEnv) routed(user int64) (HomeGrant, int64, routedStream) {
	e.t.Helper()
	node := e.node(user, user)
	e.tunnel(user, node)
	g := e.grant(user, node)
	b, o := e.stream(g.Secret)
	eventually(e.t, "the idle timer to be armed", func() bool { return e.clock.live() >= 2 })
	return g, node, routedStream{b, o}
}

func (e *homeEnv) wentOff(g HomeGrant, rs routedStream) {
	e.t.Helper()
	if !ended(e.t, rs.browser) {
		e.t.Fatal("the browser side is still attached")
	}
	eventually(e.t, "the grant to leave every map", e.idle)
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusOff) {
		e.t.Fatalf("the secret still works: %d", status)
	}
}

func TestEveryEndingOfAGrantClosesItsStreamsAndRefusesItsSecret(t *testing.T) {
	for name, end := range map[string]func(e *homeEnv, node int64){
		"node removed":  func(e *homeEnv, node int64) { _ = e.s.Revoke(t.Context(), 1, node) },
		"revoke person": func(e *homeEnv, _ int64) { e.s.RevokeHome(1) },
		"renewed":       func(e *homeEnv, node int64) { _, _ = e.s.HomeRenew(t.Context(), 1, node, homeTestUID) },
		"expiry":        func(e *homeEnv, _ int64) { e.clock.advance(homeGrantLife) },
		"service close": func(e *homeEnv, _ int64) { _ = e.s.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			e := newHomeEnv(t)
			g, node, rs := e.routed(1)
			if _, err := rs.browser.Write([]byte("x")); err != nil {
				t.Fatal(err)
			}
			end(e, node)
			if name == "renewed" {
				eventually(t, "the old stream to end", func() bool { return ended(t, rs.browser) })
				if _, status := e.openOrigin(g.Secret); status != int(homeStatusOff) {
					t.Fatalf("the old secret works: %d", status)
				}
				return
			}
			if name == "service close" {
				if !ended(t, rs.browser) {
					t.Fatal("still attached")
				}
				return
			}
			e.wentOff(g, rs)
		})
	}
}

func TestRemovingOneNodeLeavesAnotherPersonsAndTheSelectedNodesGrant(t *testing.T) {
	e := newHomeEnv(t)
	ga, nodeA, rsA := e.routed(1)
	other := e.node(1, 3)
	e.tunnel(1, other)
	gb, _, rsB := e.routed(2)
	if err := e.s.Revoke(t.Context(), 1, other); err != nil {
		t.Fatal(err)
	}
	if _, err := rsA.browser.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
	if got := readN(t, rsA.origin, 1); got != "a" {
		t.Fatal("A's stream was cut by removing an unrelated node")
	}
	if _, err := rsB.browser.Write([]byte("b")); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Revoke(t.Context(), 1, nodeA); err != nil {
		t.Fatal(err)
	}
	if !ended(t, rsA.browser) {
		t.Fatal("A's stream survived the removal of its node")
	}
	if got := readN(t, rsB.origin, 1); got != "b" {
		t.Fatal("B's stream was cut by A's removal")
	}
	if _, status := e.openOrigin(ga.Secret); status != int(homeStatusOff) {
		t.Fatalf("A's secret: %d", status)
	}
	if _, status := e.openOrigin(gb.Secret); status != 0 {
		t.Fatalf("B's secret: %d", status)
	}
}

func TestARevokeAfterRegistrationAndBeforeTheRowReadOpensNothing(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	p := e.pause("home-registered")
	c := e.dial()
	_, _ = c.Write(homePreface(g.Secret, e.origin.port(), "127.0.0.1"))
	e.wait(p)
	done := make(chan struct{})
	go func() { e.s.RevokeHome(1); close(done) }()
	eventually(t, "the revoke to close the stream", func() bool { return e.s.home.openCount(1) >= 0 && ended(t, c) })
	e.resume("home-registered", p)
	<-done
	if e.asked.Load() != 0 {
		t.Fatal("the node was asked")
	}
	e.origin.seesNothing(t)
}

func TestARevokeAfterTheNodeAnsweredAndBeforeTheStatusGivesNoSuccess(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	p := e.pause("home-opened")
	c := e.dial()
	_, _ = c.Write(homePreface(g.Secret, e.origin.port(), "127.0.0.1"))
	e.wait(p)
	done := make(chan struct{})
	go func() { e.s.RevokeHome(1); close(done) }()
	eventually(t, "the revoke to reach the stream", func() bool { e.s.home.mu.Lock(); defer e.s.home.mu.Unlock(); return len(e.s.home.byUser) == 0 })
	e.resume("home-opened", p)
	<-done
	if status := readStatus(t, c); status == 0 {
		t.Fatal("the browser was told the stream is open")
	}
}

func TestALostRowRetiresTheGrantSoRecoveryDoesNotRevive(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	mustExec(t, e.d, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusOff) {
		t.Fatalf("status %d", status)
	}
	mustExec(t, e.d, `UPDATE users SET disabled_at=NULL WHERE id=1`)
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusOff) {
		t.Fatalf("the secret came back with the account: %d", status)
	}
	if again, err := e.s.HomeGrant(t.Context(), 1, node, homeTestUID); err != nil || again.Secret == nil {
		t.Fatalf("a new grant was not made: %v", err)
	}
}

func TestPermanentLossEndsOpenStreamsWithinTheRecheck(t *testing.T) {
	for name, lose := range map[string]string{
		"disabled":     `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`,
		"deletion":     `INSERT INTO account_deletions(user_id,requested_at,purge_at) VALUES(1,'2026-01-01T00:00:00Z','2026-02-01T00:00:00Z')`,
		"no workspace": `DELETE FROM node_workspaces`,
		"node removed": `UPDATE nodes SET removed_at=1`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newHomeEnv(t)
			e.s.home.recheck = 10 * time.Millisecond
			g, _, rs := e.routed(1)
			mustExec(t, e.d, lose)
			e.wentOff(g, rs)
		})
	}
}

func (e *homeEnv) rowMode(mode *atomic.Int32) {
	e.s.home.row = func(ctx context.Context, n, u int64) (string, lossEpochs, error) {
		switch mode.Load() {
		case 1:
			return "", lossEpochs{}, errors.New("database is locked")
		case 2:
			<-ctx.Done()
			return "", lossEpochs{}, ctx.Err()
		}
		return e.identity(u), e.epochs(n, u), nil
	}
}

func TestAStalledRecheckClosesTheStreamsOfTheGrant(t *testing.T) {
	e := newHomeEnv(t, withRowWait(300*time.Millisecond))
	e.s.home.recheck = 10 * time.Millisecond
	var mode atomic.Int32
	e.rowMode(&mode)
	_, _, rs := e.routed(1)
	mode.Store(2)
	if !ended(t, rs.browser) {
		t.Fatal("a stalled recheck left the stream open")
	}
}

func TestADatabaseErrorOrAStalledReadOpensNoStreamAndKeepsTheGrant(t *testing.T) {
	e := newHomeEnv(t, withRowWait(300*time.Millisecond))
	var mode atomic.Int32
	e.rowMode(&mode)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	mode.Store(2)
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusFailed) {
		t.Fatalf("a stalled admission: %d", status)
	}
	mode.Store(1)
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusFailed) {
		t.Fatalf("an admission with a database error: %d", status)
	}
	mode.Store(0)
	if _, status := e.openOrigin(g.Secret); status != 0 {
		t.Fatalf("the grant did not survive a database error: %d", status)
	}
}

func TestATunnelThatDropsClosesStreamsKeepsTheGrantAndAReplacementWorks(t *testing.T) {
	e := newHomeEnv(t)
	g, node, rs := e.routed(1)
	res := e.s.reg.Current(node)
	if err := res.Close(); err != nil {
		t.Fatal(err)
	}
	if !ended(t, rs.browser) {
		t.Fatal("the browser side outlived the tunnel")
	}
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusOffline) {
		t.Fatalf("no tunnel: %d", status)
	}
	before := e.origin
	_ = before
	e.tunnel(1, node)
	if _, status := e.openOrigin(g.Secret); status != 0 {
		t.Fatalf("the replacement tunnel: %d", status)
	}
}

func TestAStreamThatNeverCarriesAByteEndsAfterFiveMinutes(t *testing.T) {
	e := newHomeEnv(t)
	_, _, rs := e.routed(1)
	e.clock.advance(homeIdleTimeout + time.Second)
	if !ended(t, rs.browser) {
		t.Fatal("a silent stream stayed open")
	}
}

func TestAStreamWithNoBytesEndsAfterFiveMinutesAndTrafficKeepsItOpen(t *testing.T) {
	e := newHomeEnv(t)
	_, _, rs := e.routed(1)
	resets := e.clock.resets()
	if _, err := rs.browser.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
	readN(t, rs.origin, 1)
	eventually(t, "traffic to restart the idle timer", func() bool { return e.clock.resets() > resets })
	resets = e.clock.resets()
	e.clock.advance(homeIdleTimeout - time.Second)
	if _, err := rs.browser.Write([]byte("b")); err != nil {
		t.Fatal(err)
	}
	readN(t, rs.origin, 1)
	eventually(t, "the second byte to restart the idle timer", func() bool { return e.clock.resets() > resets })
	e.clock.advance(homeIdleTimeout + time.Second)
	if !ended(t, rs.browser) {
		t.Fatal("an idle stream stayed open")
	}
}

func TestRevokingWhileTheDownloadCopyIsBlockedOnTheNodeJoinsBothCopies(t *testing.T) {
	e := newHomeEnv(t)
	_, node, rs := e.routed(1)
	done := make(chan struct{})
	go func() { _ = e.s.Revoke(t.Context(), 1, node); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the revoke is stuck on a blocked read")
	}
	if !ended(t, rs.browser) || e.s.home.openCount(1) != 0 {
		t.Fatal("a copy is still running")
	}
}

func TestWhenTheNodeEndsTheRequestTheSilentBrowserSideIsReleased(t *testing.T) {
	e := newHomeEnv(t)
	_, _, rs := e.routed(1)
	if _, err := rs.origin.Write([]byte("last")); err != nil {
		t.Fatal(err)
	}
	_ = rs.origin.Close()
	if got := readN(t, rs.browser, 4); got != "last" {
		t.Fatalf("the final bytes: %q", got)
	}
	eventually(t, "the slot to be released without idle expiry", func() bool { return e.s.home.openCount(1) == 0 })
}

func TestATunnelDyingWhileBothCopiesAreBlockedEndsTheStream(t *testing.T) {
	e := newHomeEnv(t)
	_, node, rs := e.routed(1)
	_ = e.s.reg.Current(node).Close()
	if !ended(t, rs.browser) {
		t.Fatal("the stream outlived its tunnel")
	}
	eventually(t, "the slot", func() bool { return e.s.home.openCount(1) == 0 })
}

func TestTheOpenTimerIsNotTheStreamsLifetimeAndALateAnswerIsClosed(t *testing.T) {
	e := newHomeEnv(t, withOpenWait(150*time.Millisecond))
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	b, o := e.stream(g.Secret)
	time.Sleep(300 * time.Millisecond)
	if _, err := b.Write([]byte("late")); err != nil {
		t.Fatal(err)
	}
	if got := readN(t, o, 4); got != "late" {
		t.Fatalf("the stream died at the open deadline: %q", got)
	}
	slow := e.node(1, 3)
	var delay atomic.Bool
	e.tunnelWith(1, slow, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if delay.Load() {
				time.Sleep(600 * time.Millisecond)
			}
			h.ServeHTTP(w, r)
		})
	}, nil)
	delay.Store(true)
	again, err := e.s.HomeGrant(t.Context(), 1, slow, homeTestUID)
	if err != nil {
		t.Fatal(err)
	}
	if _, status := e.openOrigin(again.Secret); status != int(homeStatusFailed) {
		t.Fatalf("a node that answers after the deadline: %d", status)
	}
	e.origin.seesNothing(t)
}

type blockingCloser struct {
	net.Conn
	gate chan struct{}
}

func (b blockingCloser) Close() error {
	<-b.gate
	return errors.New("close failed")
}

func TestRemovalRevokesTheBridgeBeforeTheRegistryCloseAndEvenWhenItFails(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	gate := make(chan struct{})
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(gate) }) })
	e.tunnelWith(1, node, nil, func(c net.Conn) io.Closer { return blockingCloser{Conn: c, gate: gate} })
	g := e.grant(1, node)
	b, _ := e.stream(g.Secret)
	result := make(chan error, 1)
	go func() { result <- e.s.Revoke(t.Context(), 1, node) }()
	if !ended(t, b) {
		t.Fatal("the stream waited for the registry's close")
	}
	release.Do(func() { close(gate) })
	if err := <-result; err == nil {
		t.Fatal("the failing close was swallowed")
	}
}

type slowCloser struct {
	net.Conn
	delay time.Duration
}

func (s slowCloser) Close() error {
	err := s.Conn.Close()
	time.Sleep(s.delay)
	return err
}

func TestAnOpenThatLosesItsTunnelIsOfflineAndNotRetriedOnAReplacement(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	res := e.tunnelWith(1, node, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-gate
			h.ServeHTTP(w, r)
		})
	}, func(c net.Conn) io.Closer { return slowCloser{Conn: c, delay: 500 * time.Millisecond} })
	g := e.grant(1, node)
	c := e.dial()
	_, _ = c.Write(homePreface(g.Secret, e.origin.port(), "127.0.0.1"))
	eventually(t, "the open to be pending", func() bool { return e.asked.Load() == 0 && e.s.home.openCount(1) == 1 })
	time.Sleep(100 * time.Millisecond)
	_ = res.Close()
	e.tunnel(1, node)
	if status := readStatus(t, c); status != int(homeStatusOffline) {
		t.Fatalf("status %d", status)
	}
	e.origin.seesNothing(t)
}

func TestATunnelDyingWhileTheBrowserSideReadsNothingEndsTheStream(t *testing.T) {
	e := newHomeEnv(t)
	_, node, rs := e.routed(1)
	go func() {
		chunk := make([]byte, 64<<10)
		for {
			if _, err := rs.origin.Write(chunk); err != nil {
				return
			}
		}
	}()
	time.Sleep(300 * time.Millisecond)
	_ = e.s.reg.Current(node).Close()
	eventually(t, "the stream to end though the browser side reads nothing", func() bool { return e.s.home.openCount(1) == 0 })
}

func TestTheNumberOfGrantsIsBounded(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	placeholders := make([][32]byte, 0, homeMaxGrants)
	e.s.home.mu.Lock()
	for i := range homeMaxGrants {
		key := [32]byte{byte(i), byte(i >> 8), 1}
		placeholders = append(placeholders, key)
		e.s.home.grants[key] = &homeGrant{}
	}
	e.s.home.mu.Unlock()
	t.Cleanup(func() {
		e.s.home.mu.Lock()
		defer e.s.home.mu.Unlock()
		for _, key := range placeholders {
			delete(e.s.home.grants, key)
		}
	})
	if _, err := e.s.HomeGrant(t.Context(), 1, node, homeTestUID); err == nil {
		t.Fatal("a grant was made past the cap")
	}
}

func TestTheNodesRefusalsReachTheWorkerAsTheirStatus(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	var code atomic.Int32
	e.tunnelWith(1, node, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if c := code.Load(); c != 0 {
				w.WriteHeader(int(c))
				return
			}
			h.ServeHTTP(w, r)
		})
	}, nil)
	g := e.grant(1, node)
	for want, answer := range map[byte]int32{homeStatusRefused: 403, homeStatusBusy: 503, homeStatusFailed: 418} {
		code.Store(answer)
		if _, status := e.openOrigin(g.Secret); status != int(want) {
			t.Errorf("the node answered %d: status %d, want %d", answer, status, want)
		}
	}
	code.Store(0)
	if _, status := e.openOrigin(g.Secret); status != 0 {
		t.Fatalf("a refusal ended the grant: %d", status)
	}
}

func TestAGrantEndedBetweenTheNodesAnswerAndTheStatusGetsNoSuccess(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	p := e.pause("home-opened")
	c := e.dial()
	_, _ = c.Write(homePreface(g.Secret, e.origin.port(), "127.0.0.1"))
	e.wait(p)
	e.s.home.mu.Lock()
	e.s.home.endLocked(e.s.home.byUser[1])
	e.s.home.mu.Unlock()
	e.resume("home-opened", p)
	if status := readStatus(t, c); status == 0 {
		t.Fatal("the browser was told the stream is open after its grant ended")
	}
}

type lateClient struct {
	wait time.Duration
	body *closeWatch
}

type closeWatch struct {
	io.Reader
	closed atomic.Bool
}

func (c *closeWatch) Close() error { c.closed.Store(true); return nil }

func (l lateClient) RoundTrip(*http.Request) (*http.Response, error) {
	time.Sleep(l.wait)
	return &http.Response{StatusCode: http.StatusOK, Body: l.body}, nil
}

func TestAnAnswerThatArrivesAfterTheOpenTimerFiredIsClosedAndFails(t *testing.T) {
	e := newHomeEnv(t, withOpenWait(30*time.Millisecond))
	conn, _ := net.Pipe()
	st := &homeSession{conn: conn}
	st.ctx, st.cancel = context.WithCancel(t.Context())
	st.pr, st.pw = io.Pipe()
	res := &Reservation{done: make(chan struct{})}
	body := &closeWatch{Reader: strings.NewReader("")}
	got, code := e.s.openHome(st, res, lateClient{wait: 200 * time.Millisecond, body: body}, "127.0.0.1:80", "id")
	if got != nil || code != homeStatusFailed || !body.closed.Load() {
		t.Fatalf("body %v code %d closed %v", got, code, body.closed.Load())
	}
}

func (e *homeEnv) holdStream(user int64, conn net.Conn) *homeSession {
	e.t.Helper()
	st := &homeSession{}
	st.ctx, st.cancel = context.WithCancel(e.t.Context())
	st.pr, st.pw = io.Pipe()
	st.conn = conn
	if conn == nil {
		st.conn, _ = net.Pipe()
	}
	m := e.s.home
	m.mu.Lock()
	st.g = m.byUser[user]
	st.g.streams[st] = struct{}{}
	m.open[user]++
	m.mu.Unlock()
	e.t.Cleanup(func() { m.leave(st) })
	return st
}

func notWithin(t *testing.T, done <-chan error, what string) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("%s (%v)", what, err)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestARevokeRefusesTheLiveGrantWhileItWaitsForAnEarlierOneToDrain(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	e.grant(1, node)
	stuck := e.holdStream(1, nil)
	m := e.s.home
	m.mu.Lock()
	epoch := m.epoch
	m.mu.Unlock()
	expired := make(chan error, 1)
	go func() { e.s.expireHome(stuck.g); expired <- nil }()
	eventually(t, "the first grant to leave the live map", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.byUser[1] == nil
	})
	live := e.grant(1, node)
	revoked := make(chan error, 1)
	go func() { e.s.RevokeHome(1); revoked <- nil }()
	eventually(t, "the revoke to start", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.epoch > epoch+1
	})
	if _, status := e.openOrigin(live.Secret); status != int(homeStatusOff) {
		t.Errorf("the live grant's secret was admitted during the revoke: %d", status)
	}
	m.leave(stuck)
	if err := <-revoked; err != nil {
		t.Fatal(err)
	}
	if err := <-expired; err != nil {
		t.Fatal(err)
	}
}

func TestOverlappingRenewalsNeverReturnADeadSecretOrSkipAnOlderStream(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	e.grant(1, node)
	stuck := e.holdStream(1, nil)
	m := e.s.home
	renew := func() chan error {
		out := make(chan error, 1)
		go func() { _, err := e.s.HomeRenew(t.Context(), 1, node, homeTestUID); out <- err }()
		return out
	}
	first := renew()
	eventually(t, "the first renewal to install its grant", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.byUser[1] != nil && m.byUser[1] != stuck.g
	})
	second := renew()
	notWithin(t, first, "the first renewal returned while the original stream was registered")
	notWithin(t, second, "the second renewal returned while the original stream was registered")
	m.leave(stuck)
	if err := <-first; !errors.Is(err, ErrRefused) {
		t.Fatalf("the first renewal returned a secret that was already retired: %v", err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
}

func TestATunnelThatIsReplacedAfterTheNodeAnsweredAndBeforeTheStatusIsOffline(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	p := e.pause("home-opened")
	c := e.dial()
	_, _ = c.Write(homePreface(g.Secret, e.origin.port(), "127.0.0.1"))
	e.wait(p)
	if err := e.s.reg.Current(node).Close(); err != nil {
		t.Fatal(err)
	}
	e.tunnel(1, node)
	e.resume("home-opened", p)
	if status := readStatus(t, c); status != int(homeStatusOffline) {
		t.Fatalf("status %d, want offline", status)
	}
}

func TestARefusedAdmissionRetiresItsGrantBeforeTheStatusCanBeSeen(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	p := e.pause("home-registered")
	c := e.dial()
	_, _ = c.Write(homePreface(g.Secret, e.origin.port(), "127.0.0.1"))
	e.wait(p)
	mustExec(t, e.d, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
	m := e.s.home
	m.mu.Lock()
	unlocked := false
	unlock := func() {
		if !unlocked {
			unlocked = true
			m.mu.Unlock()
		}
	}
	t.Cleanup(unlock)
	e.resume("home-registered", p)
	_ = c.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
	var b [1]byte
	if n, _ := c.Read(b[:]); n == 1 {
		t.Fatalf("the refusal %d was visible while the grant was still live", b[0])
	}
	unlock()
	if status := readStatus(t, c); status != int(homeStatusOff) {
		t.Fatalf("status %d", status)
	}
}

func TestExpiryReturnsOnlyAfterItsStreamsHaveLeft(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.grant(1, node)
	stuck := e.holdStream(1, nil)
	expired := make(chan error, 1)
	go func() { e.s.expireHome(stuck.g); expired <- nil }()
	notWithin(t, expired, "the expiry returned while a stream was still counted")
	e.s.home.leave(stuck)
	if err := <-expired; err != nil {
		t.Fatal(err)
	}
}

type gateConn struct {
	net.Conn
	entered chan struct{}
	gate    chan struct{}
	once    sync.Once
	err     error
}

func (c *gateConn) open() { c.once.Do(func() { close(c.gate) }) }

func newGateConn() *gateConn {
	a, _ := net.Pipe()
	return &gateConn{Conn: a, entered: make(chan struct{}, 1), gate: make(chan struct{})}
}

func (c *gateConn) Write(b []byte) (int, error) {
	select {
	case c.entered <- struct{}{}:
	default:
	}
	<-c.gate
	if c.err != nil {
		return 0, c.err
	}
	return len(b), nil
}

func (c *gateConn) SetWriteDeadline(time.Time) error { return nil }

func (e *homeEnv) gatedAnnounce(gc *gateConn) (*homeSession, *Reservation, chan bool) {
	e.t.Helper()
	node := e.node(1, 1)
	e.tunnel(1, node)
	e.grant(1, node)
	st := e.holdStream(1, gc)
	e.t.Cleanup(gc.open)
	res := e.s.reg.Current(node)
	announced := make(chan bool, 1)
	go func() { announced <- st.announce(res) }()
	return st, res, announced
}

func TestTheStatusIsWrittenBeforeTheTunnelCanBeReplaced(t *testing.T) {
	e := newHomeEnv(t)
	gc := newGateConn()
	st, res, announced := e.gatedAnnounce(gc)
	<-gc.entered
	replaced := make(chan struct{})
	go func() {
		defer close(replaced)
		e.tunnelWith(1, st.g.node, nil, func(c net.Conn) io.Closer {
			time.Sleep(300 * time.Millisecond)
			return c
		})
	}()
	defer func() {
		gc.open()
		<-replaced
	}()
	select {
	case <-res.done:
		t.Fatal("the tunnel was replaced while its status was still being written")
	case <-time.After(300 * time.Millisecond):
	}
	gc.open()
	if !<-announced {
		t.Fatal("the status was not sent")
	}
	select {
	case <-res.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the replacement never went through")
	}
}

func TestAGrantsEndIsPublishedOnlyAfterAStatusBeingWrittenIsDone(t *testing.T) {
	e := newHomeEnv(t)
	gc := newGateConn()
	st, _, announced := e.gatedAnnounce(gc)
	<-gc.entered
	revoked := make(chan error, 1)
	go func() { e.s.RevokeHome(1); revoked <- nil }()
	select {
	case <-st.g.stopped:
		t.Fatal("the grant was ended while its status was still being written")
	case <-time.After(300 * time.Millisecond):
	}
	gc.open()
	if !<-announced {
		t.Fatal("the status was not sent")
	}
	select {
	case <-st.g.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the grant never ended")
	}
	e.s.home.leave(st)
	if err := <-revoked; err != nil {
		t.Fatal(err)
	}
}

func TestAStatusThatCouldNotBeWrittenStartsNoRelay(t *testing.T) {
	e := newHomeEnv(t)
	gc := newGateConn()
	gc.err = errors.New("the worker is gone")
	gc.open()
	_, _, announced := e.gatedAnnounce(gc)
	if <-announced {
		t.Fatal("a failed status write was reported as an open stream")
	}
}
