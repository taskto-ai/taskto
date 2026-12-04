package nodes

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/drain"
)

type logCapture struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *logCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

func (c *logCapture) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func (e *homeEnv) silent(uid uint32) net.Conn {
	e.t.Helper()
	e.uid.Store(uid)
	before := e.slots(uid)
	c := e.dial()
	eventually(e.t, "the connection to take a slot", func() bool { return e.slots(uid) > before || closedByPeer(c) })
	return c
}

func closedByPeer(c net.Conn) bool {
	_ = c.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	_, err := c.Read(make([]byte, 1))
	return err != nil && !isTimeout(err)
}

func (e *homeEnv) slots(uid uint32) int {
	e.s.home.mu.Lock()
	defer e.s.home.mu.Unlock()
	return e.s.home.perUID[uid]
}

func TestPrefaceSlotsAreBoundedPerUIDAndInAllAndReturn(t *testing.T) {
	e := newHomeEnv(t, withPreface(1500*time.Millisecond))
	var held []net.Conn
	for range homePrefaceUserSlots {
		held = append(held, e.silent(1))
	}
	e.uid.Store(1)
	if !refusedAtOnce(e.dial()) {
		t.Fatal("a ninth preface of one uid was accepted")
	}
	node := e.node(2, 2)
	e.tunnel(2, node)
	g, err := e.s.HomeGrant(t.Context(), 2, node, 2)
	if err != nil {
		t.Fatal(err)
	}
	e.uid.Store(2)
	if _, status := e.openOrigin(g.Secret); status != 0 {
		t.Fatalf("another uid was starved by the first: %d", status)
	}
	for _, c := range held {
		if !ended(t, c) {
			t.Fatal("a silent preface outlived its deadline")
		}
	}
	eventually(t, "the slots to return", func() bool { return e.slots(1) == 0 })
}

func TestPrefaceSlotsAreBoundedInAll(t *testing.T) {
	e := newHomeEnv(t, withPreface(time.Minute))
	for uid := uint32(10); uid < 10+homePrefaceSlots/homePrefaceUserSlots; uid++ {
		for range homePrefaceUserSlots {
			e.silent(uid)
		}
	}
	e.uid.Store(99)
	if !refusedAtOnce(e.dial()) {
		t.Fatal("a 65th preface was accepted")
	}
}

func TestThePrefaceSlotIsHeldUntilRegistrationAndTheDeadlineIsClearedAfterIt(t *testing.T) {
	e := newHomeEnv(t, withPreface(1500*time.Millisecond))
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	p := e.pause("home-preface-read")
	var conns []net.Conn
	for range homePrefaceUserSlots {
		c := e.dial()
		_, _ = c.Write(homePreface(g.Secret, e.origin.port(), "127.0.0.1"))
		e.wait(p)
		conns = append(conns, c)
	}
	e.uid.Store(homeTestUID)
	if !refusedAtOnce(e.dial()) {
		t.Fatal("a ninth connection was accepted while eight sat between parsing and registration")
	}
	e.resume("home-preface-read", p)
	for _, c := range conns {
		if readStatus(t, c) != 0 {
			t.Fatal("a paused preface was refused")
		}
		e.origin.next(t)
	}
	e.stream(g.Secret)
	b, o := e.stream(g.Secret)
	time.Sleep(2 * time.Second)
	if _, err := b.Write([]byte("late")); err != nil {
		t.Fatal(err)
	}
	if got := readN(t, o, 4); got != "late" {
		t.Fatalf("the preface deadline cut a live stream: %q", got)
	}
}

func TestShutdownEndsAnEmptyListenerAHalfOpenConnectionAndAnOpenStream(t *testing.T) {
	e := newHomeEnv(t, withPreface(time.Minute))
	g, _, rs := e.routed(1)
	p := e.pause("home-preface-start")
	half := e.dial()
	_, _ = half.Write([]byte("TT"))
	e.wait(p)
	e.tracker.Stop()
	e.resume("home-preface-start", p)
	if err := <-e.served; err != nil {
		t.Fatal(err)
	}
	if err := e.tracker.Wait(3 * time.Second); err != nil {
		t.Fatal(err)
	}
	if !ended(t, rs.browser) || !ended(t, half) {
		t.Fatal("a connection survived the drain")
	}
	if _, err := net.DialTimeout("tcp", e.ln.Addr().String(), 200*time.Millisecond); err == nil {
		t.Fatal("the listener still accepts")
	}
	_ = g
}

func TestServingOnAStoppedTrackerOrAClosedServiceRefusesAndClosesTheListener(t *testing.T) {
	e := newHomeEnv(t)
	stopped := drain.New()
	stopped.Stop()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.ServeHome(ln, stopped); err == nil {
		t.Fatal("served on a stopped tracker")
	}
	if _, err := ln.Accept(); err == nil {
		t.Fatal("the listener stayed open")
	}
	node := e.node(1, 1)
	_ = e.s.Close()
	if _, err := e.s.HomeGrant(t.Context(), 1, node, homeTestUID); err == nil {
		t.Fatal("a grant was made after Close")
	}
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.ServeHome(ln2, drain.New()); err == nil {
		t.Fatal("served after Close")
	}
}

func TestNothingAboutAStreamIsLoggedAndTheSecretIsNotInAnyOutput(t *testing.T) {
	capture := &logCapture{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(capture, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	e := newHomeEnv(t)
	g, _, rs := e.routed(1)
	_, _ = rs.browser.Write([]byte("hello"))
	for _, host := range []string{"192.0.2.77", "localhost"} {
		if _, status := e.open(g.Secret, 443, host); status == 0 {
			t.Fatalf("%s opened", host)
		}
	}
	e.s.RevokeHome(1)
	out := capture.String()
	for _, needle := range []string{"192.0.2.77", hex.EncodeToString(g.Secret), base64.StdEncoding.EncodeToString(g.Secret), base64.RawURLEncoding.EncodeToString(g.Secret), "127.0.0.1"} {
		if strings.Contains(out, needle) {
			t.Errorf("the log holds %q", needle)
		}
	}
}
