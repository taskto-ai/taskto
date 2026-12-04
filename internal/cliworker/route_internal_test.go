//go:build linux

package cliworker

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/homewire"
)

type authorizerFunc func(conn *net.TCPConn, group int) error

func (f authorizerFunc) authorize(conn *net.TCPConn, group int) error { return f(conn, group) }

var allowAll = authorizerFunc(func(*net.TCPConn, int) error { return nil })

type fakeHome struct {
	ln       net.Listener
	status   byte
	silent   bool
	delay    time.Duration
	accepted atomic.Int64
	mu       sync.Mutex
	prefaces [][]byte
	conns    chan net.Conn
	all      []net.Conn
	loop     chan struct{}
}

func newFakeHome(t *testing.T, status byte) *fakeHome {
	t.Helper()
	dir, err := os.MkdirTemp("", "rh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "h.sock"))
	if err != nil {
		t.Fatal(err)
	}
	h := &fakeHome{ln: ln, status: status, conns: make(chan net.Conn, 64), loop: make(chan struct{})}
	t.Cleanup(h.closeAll)
	go func() {
		defer close(h.loop)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			h.mu.Lock()
			h.all = append(h.all, c)
			h.mu.Unlock()
			h.accepted.Add(1)
			go h.serve(c)
		}
	}()
	return h
}

func (h *fakeHome) closeAll() {
	_ = h.ln.Close()
	<-h.loop
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.all {
		c.Close()
	}
}

func (h *fakeHome) serve(c net.Conn) {
	head := make([]byte, 4+1+homewire.SecretSize+2+1)
	if _, err := io.ReadFull(c, head); err != nil {
		c.Close()
		return
	}
	host := make([]byte, head[len(head)-1])
	if _, err := io.ReadFull(c, host); err != nil {
		c.Close()
		return
	}
	h.mu.Lock()
	h.prefaces = append(h.prefaces, append(head, host...))
	h.mu.Unlock()
	if h.silent {
		h.conns <- c
		return
	}
	time.Sleep(h.delay)
	_, _ = c.Write([]byte{h.status})
	if h.status == homewire.StatusOK {
		h.conns <- c
		return
	}
	c.Close()
}

func (h *fakeHome) path() string { return h.ln.Addr().String() }

func secretBytes(b byte) [homewire.SecretSize]byte {
	var s [homewire.SecretSize]byte
	for i := range s {
		s[i] = b
	}
	return s
}

func startRoute(t *testing.T, srv *routeServer) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		srv.serve(ln)
		close(done)
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
	})
	return ln.Addr().String()
}

func (h *fakeHome) upstream(t *testing.T) net.Conn {
	t.Helper()
	select {
	case c := <-h.conns:
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("home.sock was never reached")
		return nil
	}
}

func establish(t *testing.T, addr string, home *fakeHome) (net.Conn, net.Conn) {
	t.Helper()
	conn, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(conn, "CONNECT example.com:443 HTTP/1.1\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	const want = "HTTP/1.1 200 Connection Established\r\n\r\n"
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != want {
		t.Fatalf("the relay answered %q (%v)", got, err)
	}
	up := home.upstream(t)
	t.Cleanup(func() { up.Close() })
	return conn, up
}

func routeTo(t *testing.T, home *fakeHome, peers routeAuthorizer, opts ...func(*routeServer)) (*routeServer, string) {
	t.Helper()
	srv := newRouteServer(home.path(), secretBytes(5), peers, 1)
	for _, opt := range opts {
		opt(srv)
	}
	addr := startRoute(t, srv)
	t.Cleanup(home.closeAll)
	return srv, addr
}

func exchange(t *testing.T, addr, request string) string {
	t.Helper()
	conn, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(conn, request)
	b, _ := io.ReadAll(conn)
	return string(b)
}

func TestRouteParsesOnlyConnect(t *testing.T) {
	long := "CONNECT example.com:443 HTTP/1.1\r\nX-Pad: " + strings.Repeat("a", 9000) + "\r\n\r\n"
	for name, tc := range map[string]struct {
		request string
		reply   string
	}{
		"no port":                   {"CONNECT example.com HTTP/1.1\r\n\r\n", ""},
		"port zero":                 {"CONNECT example.com:0 HTTP/1.1\r\n\r\n", ""},
		"port too big":              {"CONNECT example.com:65536 HTTP/1.1\r\n\r\n", ""},
		"port sign":                 {"CONNECT example.com:+443 HTTP/1.1\r\n\r\n", ""},
		"userinfo":                  {"CONNECT user@example.com:443 HTTP/1.1\r\n\r\n", ""},
		"path":                      {"CONNECT example.com:443/x HTTP/1.1\r\n\r\n", ""},
		"unclosed bracket":          {"CONNECT [::1:443 HTTP/1.1\r\n\r\n", ""},
		"space in the host":         {"CONNECT exa%20mple.com:443 HTTP/1.1\r\n\r\n", ""},
		"zone":                      {"CONNECT [fe80::1%25eth0]:443 HTTP/1.1\r\n\r\n", ""},
		"empty host":                {"CONNECT :443 HTTP/1.1\r\n\r\n", ""},
		"long host":                 {"CONNECT " + strings.Repeat("a", 254) + ":443 HTTP/1.1\r\n\r\n", ""},
		"content length":            {"CONNECT example.com:443 HTTP/1.1\r\nContent-Length: 5\r\n\r\nhello", ""},
		"content length zero":       {"CONNECT example.com:443 HTTP/1.1\r\nContent-Length: 0\r\n\r\n", ""},
		"chunked":                   {"CONNECT example.com:443 HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n", ""},
		"chunked and nothing after": {"CONNECT example.com:443 HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n", ""},
		"upgrade":                   {"CONNECT example.com:443 HTTP/1.1\r\nUpgrade: websocket\r\n\r\n", ""},
		"pipelined bytes":           {"CONNECT example.com:443 HTTP/1.1\r\n\r\nGET / HTTP/1.1\r\n\r\n", ""},
		"an oversized head":         {long, ""},
		"not HTTP":                  {"\x16\x03\x01\x02\x00\x01\x00\x01\xfc\x03\x03", ""},
		"a second request first":    {"GET / HTTP/1.1\r\nHost: a\r\n\r\nCONNECT example.com:443 HTTP/1.1\r\n\r\n", ""},
		"plain http":                {"GET http://example.com/ HTTP/1.1\r\nHost: example.com\r\n\r\n", "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"},
		"post":                      {"POST http://example.com/ HTTP/1.1\r\nHost: example.com\r\n\r\n", "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"},
	} {
		t.Run(name, func(t *testing.T) {
			home := newFakeHome(t, homewire.StatusOK)
			_, addr := routeTo(t, home, allowAll)
			if got := exchange(t, addr, tc.request); got != tc.reply {
				t.Errorf("the browser got %q, want %q", got, tc.reply)
			}
			time.Sleep(20 * time.Millisecond)
			if n := home.accepted.Load(); n != 0 {
				t.Errorf("home.sock saw %d connections", n)
			}
		})
	}
}

func TestRoutePrefaceHasTheTargetAndTheSecret(t *testing.T) {
	for _, tc := range []struct {
		target, host string
		port         int
	}{
		{"example.com:443", "example.com", 443},
		{"[2001:db8::1]:8443", "2001:db8::1", 8443},
		{"203.0.113.7:80", "203.0.113.7", 80},
		{"localhost:80", "localhost", 80},
	} {
		home := newFakeHome(t, homewire.StatusOK)
		_, addr := routeTo(t, home, allowAll)
		got := exchange2(t, addr, "CONNECT "+tc.target+" HTTP/1.1\r\nHost: "+tc.target+"\r\n\r\n", home)
		if got != "HTTP/1.1 200 Connection Established\r\n\r\n" {
			t.Fatalf("%s: %q", tc.target, got)
		}
		want, _ := homewire.AppendPreface(nil, secretBytes(5), tc.host, tc.port)
		home.mu.Lock()
		have := home.prefaces
		home.mu.Unlock()
		if len(have) != 1 || !bytes.Equal(have[0], want) {
			t.Errorf("%s: preface %x, want %x", tc.target, have, want)
		}
	}
}

func exchange2(t *testing.T, addr, request string, home *fakeHome) string {
	t.Helper()
	conn, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(conn, request)
	want := len("HTTP/1.1 200 Connection Established\r\n\r\n")
	b := make([]byte, want)
	n, _ := io.ReadFull(conn, b)
	return string(b[:n])
}

func TestRouteMapsTheStatusByte(t *testing.T) {
	for status, want := range map[byte]string{
		homewire.StatusOK:          "HTTP/1.1 200 Connection Established\r\n\r\n",
		homewire.StatusOff:         "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
		homewire.StatusNodeOffline: "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
		homewire.StatusRefused:     "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
		homewire.StatusBusy:        "HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
		homewire.StatusFailed:      "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
		77:                         "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
	} {
		t.Run(strconv.Itoa(int(status)), func(t *testing.T) {
			home := newFakeHome(t, status)
			_, addr := routeTo(t, home, allowAll)
			conn, err := net.Dial("tcp4", addr)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			_, _ = io.WriteString(conn, "CONNECT example.com:443 HTTP/1.1\r\n\r\n")
			got := make([]byte, len(want))
			if _, err := io.ReadFull(conn, got); err != nil || string(got) != want {
				t.Errorf("got %q (%v)", got, err)
			}
		})
	}
	t.Run("home.sock is not there", func(t *testing.T) {
		srv := newRouteServer(filepath.Join(t.TempDir(), "none.sock"), secretBytes(5), allowAll, 1)
		addr := startRoute(t, srv)
		if got := exchange(t, addr, "CONNECT example.com:443 HTTP/1.1\r\n\r\n"); !strings.HasPrefix(got, "HTTP/1.1 502 ") {
			t.Errorf("got %q", got)
		}
	})
}

func TestRouteSendsNothingToAnUnauthorizedPeer(t *testing.T) {
	home := newFakeHome(t, homewire.StatusOK)
	refuse := authorizerFunc(func(*net.TCPConn, int) error { return errRoutePeer })
	_, addr := routeTo(t, home, refuse)
	for _, request := range []string{
		"CONNECT example.com:443 HTTP/1.1\r\n\r\n",
		"GET http://example.com/ HTTP/1.1\r\nHost: example.com\r\n\r\n",
	} {
		if got := exchange(t, addr, request); got != "" {
			t.Errorf("an unauthorized peer got %q", got)
		}
	}
	if home.accepted.Load() != 0 {
		t.Error("home.sock was asked")
	}
}

func TestRouteAuthorizesBeforeTheHeadWithTheGroupItWasGiven(t *testing.T) {
	home := newFakeHome(t, homewire.StatusOK)
	var seen atomic.Int64
	var calls atomic.Int64
	asked := authorizerFunc(func(c *net.TCPConn, group int) error {
		seen.Store(int64(group))
		calls.Add(1)
		return nil
	})
	_, addr := routeTo(t, home, asked, func(s *routeServer) { s.group = 4242 })
	conn, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waitUntil(t, func() bool { return calls.Load() == 1 })
	if seen.Load() != 4242 {
		t.Errorf("authorized for group %d", seen.Load())
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(conn, "CONNECT example.com:443 HTTP/1.1\r\n\r\n")
	b := make([]byte, 12)
	if _, err := io.ReadFull(conn, b); err != nil || string(b) != "HTTP/1.1 200" {
		t.Errorf("the browser got %q (%v)", b, err)
	}
	if calls.Load() != 1 {
		t.Errorf("authorized %d times for one connection", calls.Load())
	}
}

func TestRouteAnIdleStrangerDoesNotHoldASlotAndTheBrowserIsStillServed(t *testing.T) {
	home := newFakeHome(t, homewire.StatusOK)
	var open atomic.Bool
	var strangers atomic.Int64
	peers := authorizerFunc(func(*net.TCPConn, int) error {
		if open.Load() {
			return nil
		}
		strangers.Add(1)
		return errRoutePeer
	})
	srv, addr := routeTo(t, home, peers, func(s *routeServer) {
		s.slots = make(chan struct{}, 2)
		s.headTimeout = time.Minute
	})
	var idle []net.Conn
	defer func() {
		for _, c := range idle {
			c.Close()
		}
	}()
	for range 2 {
		c, err := net.Dial("tcp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		idle = append(idle, c)
	}
	waitUntil(t, func() bool { return strangers.Load() == 2 && len(srv.slots) == 0 })
	for _, c := range idle {
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if n, err := c.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
			t.Errorf("an idle stranger was left open: %d %v", n, err)
		}
	}
	open.Store(true)
	if got := exchange2(t, addr, "CONNECT example.com:443 HTTP/1.1\r\n\r\n", home); !strings.HasPrefix(got, "HTTP/1.1 200") {
		t.Errorf("the browser got %q", got)
	}
}

func openDescriptors(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func TestRouteAnAuthorizedPeerThatClosesRightAfterItsRequestLeavesNothingOpen(t *testing.T) {
	home := newFakeHome(t, homewire.StatusOK)
	var accepted atomic.Pointer[net.TCPConn]
	peers := authorizerFunc(func(c *net.TCPConn, _ int) error {
		accepted.Store(c)
		return nil
	})
	srv, addr := routeTo(t, home, peers)
	before := openDescriptors(t)
	conn, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(conn, "CONNECT example.com:443 HTTP/1.1\r\n\r\n")
	conn.Close()
	up := home.upstream(t)
	_ = up.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := up.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("the upstream of a browser that left was told %d bytes, %v", n, err)
	}
	up.Close()
	waitUntil(t, func() bool { return len(srv.slots) == 0 && openDescriptors(t) <= before })
	peer := accepted.Load()
	if peer == nil {
		t.Fatal("the connection was never authorized")
	}
	if err := peer.SetReadDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Errorf("the relay's side of the browser's connection stayed open: %v", err)
	}
}

func TestRouteCarriesBytesBothWaysAndHalfCloses(t *testing.T) {
	home := newFakeHome(t, homewire.StatusOK)
	_, addr := routeTo(t, home, allowAll)
	conn, up := establish(t, addr, home)
	_ = up.SetDeadline(time.Now().Add(10 * time.Second))

	payload := bytes.Repeat([]byte("0123456789abcdef"), 1<<18)
	var wg sync.WaitGroup
	var gotUp, gotDown []byte
	wg.Add(2)
	go func() {
		defer wg.Done()
		gotUp, _ = io.ReadAll(up)
		_, _ = up.Write(payload)
		_ = up.(*net.UnixConn).CloseWrite()
	}()
	go func() {
		defer wg.Done()
		gotDown, _ = io.ReadAll(conn)
	}()
	_, _ = conn.Write(payload)
	_ = conn.(*net.TCPConn).CloseWrite()
	wg.Wait()
	if !bytes.Equal(gotUp, payload) || !bytes.Equal(gotDown, payload) {
		t.Errorf("carried %d up and %d down of %d", len(gotUp), len(gotDown), len(payload))
	}
}

func TestRouteClosesBothSidesWhenOneEnds(t *testing.T) {
	home := newFakeHome(t, homewire.StatusOK)
	_, addr := routeTo(t, home, allowAll)
	conn, up := establish(t, addr, home)
	up.Close()
	one := make([]byte, 1)
	if _, err := conn.Read(one); err == nil {
		t.Error("the browser's side stayed open")
	} else if ne := (net.Error)(nil); errors.As(err, &ne) && ne.Timeout() {
		t.Error("the browser's side stayed open")
	}
}

func TestRouteStalledPeersAreCutOff(t *testing.T) {
	t.Run("a head that never ends", func(t *testing.T) {
		home := newFakeHome(t, homewire.StatusOK)
		_, addr := routeTo(t, home, allowAll, func(s *routeServer) { s.headTimeout = 100 * time.Millisecond })
		start := time.Now()
		if got := exchange(t, addr, "CONNECT example.com:443 HTT"); got != "" || time.Since(start) > 3*time.Second {
			t.Errorf("got %q after %s", got, time.Since(start))
		}
		if home.accepted.Load() != 0 {
			t.Error("home.sock was asked")
		}
	})
	t.Run("a home.sock that never answers", func(t *testing.T) {
		home := newFakeHome(t, homewire.StatusOK)
		home.silent = true
		_, addr := routeTo(t, home, allowAll, func(s *routeServer) { s.statusTimeout = 150 * time.Millisecond })
		start := time.Now()
		got := exchange(t, addr, "CONNECT example.com:443 HTTP/1.1\r\n\r\n")
		if !strings.HasPrefix(got, "HTTP/1.1 502 ") || time.Since(start) > 3*time.Second {
			t.Errorf("got %q after %s", got, time.Since(start))
		}
	})
}

func TestRouteAnswersASlowUpstreamThatSucceedsAfterTheHeadDeadline(t *testing.T) {
	home := newFakeHome(t, homewire.StatusOK)
	home.delay = 300 * time.Millisecond
	_, addr := routeTo(t, home, allowAll, func(s *routeServer) {
		s.headTimeout = 100 * time.Millisecond
		s.statusTimeout = 5 * time.Second
	})
	if got := exchange2(t, addr, "CONNECT example.com:443 HTTP/1.1\r\n\r\n", home); !strings.HasPrefix(got, "HTTP/1.1 200 ") {
		t.Errorf("got %q", got)
	}
}

func TestRouteBounds(t *testing.T) {
	home := newFakeHome(t, homewire.StatusOK)
	srv, addr := routeTo(t, home, allowAll, func(s *routeServer) { s.slots = make(chan struct{}, 2) })
	var held []net.Conn
	for range 2 {
		c, err := net.Dial("tcp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	waitUntil(t, func() bool { return len(srv.slots) == 2 })
	if got := exchange(t, addr, "CONNECT example.com:443 HTTP/1.1\r\n\r\n"); got != "" {
		t.Errorf("a third connection got %q", got)
	}
	for _, c := range held {
		c.Close()
	}
	waitUntil(t, func() bool { return len(srv.slots) == 0 })
	if got := exchange2(t, addr, "CONNECT example.com:443 HTTP/1.1\r\n\r\n", home); !strings.HasPrefix(got, "HTTP/1.1 200") {
		t.Errorf("after they closed: %q", got)
	}
}

func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type fakeProc struct {
	root string
}

func newFakeProc(t *testing.T) fakeProc {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "net"), 0o755); err != nil {
		t.Fatal(err)
	}
	return fakeProc{root: root}
}

func hexAddr(a *net.TCPAddr) string {
	ip := a.IP.To4()
	return fmt.Sprintf("%02X%02X%02X%02X:%04X", ip[3], ip[2], ip[1], ip[0], a.Port)
}

func (p fakeProc) table(t *testing.T, header string, lines ...string) {
	t.Helper()
	body := header + "\n"
	for _, l := range lines {
		body += l + "\n"
	}
	if err := os.WriteFile(filepath.Join(p.root, "net", "tcp"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (p fakeProc) process(t *testing.T, pid, pgrp, session int, sockets ...uint64) {
	t.Helper()
	dir := filepath.Join(p.root, strconv.Itoa(pid))
	if err := os.MkdirAll(filepath.Join(dir, "fd"), 0o755); err != nil {
		t.Fatal(err)
	}
	stat := fmt.Sprintf("%d (chro mium) S 1 %d %d 0 -1 0", pid, pgrp, session)
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
	for i, inode := range sockets {
		if err := os.Symlink("socket:["+strconv.FormatUint(inode, 10)+"]", filepath.Join(dir, "fd", strconv.Itoa(10+i))); err != nil {
			t.Fatal(err)
		}
	}
}

func tcpLine(local, remote *net.TCPAddr, state, uid int, inode uint64) string {
	return fmt.Sprintf("   0: %s %s %02X 00000000:00000000 00:00000000 00000000 %5d        0 %d 1 0000000000000000 100 0 0 10 0", hexAddr(local), hexAddr(remote), state, uid, inode)
}

func loopbackPair(t *testing.T) (client, accepted *net.TCPConn) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	c, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	a, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(); a.Close() })
	return c.(*net.TCPConn), a.(*net.TCPConn)
}

const peerHeader = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode"

func TestRoutePeersLookup(t *testing.T) {
	client, accepted := loopbackPair(t)
	cAddr, lAddr := client.LocalAddr().(*net.TCPAddr), client.RemoteAddr().(*net.TCPAddr)
	own, err := socketInode(accepted)
	if err != nil {
		t.Fatal(err)
	}
	const uid, group = 1000, 4000
	mine := tcpLine(lAddr, cAddr, 1, 0, own)
	good := tcpLine(cAddr, lAddr, 1, uid, 777)
	leader := func(p fakeProc) { p.process(t, group, group, group) }
	for name, tc := range map[string]struct {
		header string
		lines  []string
		procs  func(p fakeProc)
		ok     bool
	}{
		"the browser":         {peerHeader, []string{mine, good}, func(p fakeProc) { leader(p); p.process(t, 50, group, group, 777) }, true},
		"the leader holds it": {peerHeader, []string{mine, good}, func(p fakeProc) { p.process(t, group, group, group, 777) }, true},
		"two processes in the group": {peerHeader, []string{mine, good}, func(p fakeProc) {
			leader(p)
			p.process(t, 50, group, group, 777)
			p.process(t, 51, group, group, 777, 9)
		}, true},
		"another uid":                        {peerHeader, []string{mine, tcpLine(cAddr, lAddr, 1, uid+1, 777)}, func(p fakeProc) { leader(p); p.process(t, 50, group, group, 777) }, false},
		"the peer is not established":        {peerHeader, []string{mine, tcpLine(cAddr, lAddr, 8, uid, 777)}, func(p fakeProc) { leader(p); p.process(t, 50, group, group, 777) }, false},
		"our own socket was reset":           {peerHeader, []string{tcpLine(lAddr, cAddr, 7, 0, own), good}, func(p fakeProc) { leader(p); p.process(t, 50, group, group, 777) }, false},
		"our own socket is not in the table": {peerHeader, []string{good}, func(p fakeProc) { leader(p); p.process(t, 50, group, group, 777) }, false},
		"no peer entry":                      {peerHeader, []string{mine}, func(p fakeProc) { leader(p); p.process(t, 50, group, group, 777) }, false},
		"no inode":                           {peerHeader, []string{mine, tcpLine(cAddr, lAddr, 1, uid, 0)}, func(p fakeProc) { leader(p); p.process(t, 50, group, group, 0) }, false},
		"no holder":                          {peerHeader, []string{mine, good}, func(p fakeProc) { leader(p); p.process(t, 50, group, group, 1) }, false},
		"another group":                      {peerHeader, []string{mine, good}, func(p fakeProc) { leader(p); p.process(t, 50, group+1, group, 777) }, false},
		"another session":                    {peerHeader, []string{mine, good}, func(p fakeProc) { leader(p); p.process(t, 50, group, group+1, 777) }, false},
		"the group has no leader":            {peerHeader, []string{mine, good}, func(p fakeProc) { p.process(t, 50, group, group, 777) }, false},
		"the leader shares a session it does not lead": {peerHeader, []string{mine, good}, func(p fakeProc) {
			p.process(t, group, group, 1)
			p.process(t, 50, group, 1, 777)
		}, false},
		"a holder in another group too": {peerHeader, []string{mine, good}, func(p fakeProc) {
			leader(p)
			p.process(t, 50, group, group, 777)
			p.process(t, 51, group+1, group, 777)
		}, false},
		"a holder with no stat": {peerHeader, []string{mine, good}, func(p fakeProc) {
			leader(p)
			p.process(t, 50, group, group, 777)
			if err := os.MkdirAll(filepath.Join(p.root, "51", "fd"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("socket:[777]", filepath.Join(p.root, "51", "fd", "3")); err != nil {
				t.Fatal(err)
			}
		}, false},
		"the holder's descriptors can be read": {peerHeader, []string{mine, good}, func(p fakeProc) {
			leader(p)
			p.process(t, 50, group, group, 777)
		}, true},
		"a holder whose descriptors cannot be read": {peerHeader, []string{mine, good}, func(p fakeProc) {
			leader(p)
			p.process(t, 50, group, group, 777)
			if err := os.RemoveAll(filepath.Join(p.root, "50", "fd")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(p.root, "50", "fd"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}, false},
		"a damaged line": {peerHeader, []string{mine, good, "garbage"}, func(p fakeProc) { leader(p); p.process(t, 50, group, group, 777) }, false},
		"a short line":   {peerHeader, []string{mine, good, "0: 0100007F:0001"}, func(p fakeProc) { leader(p); p.process(t, 50, group, group, 777) }, false},
		"no header":      {"", []string{mine, good}, func(p fakeProc) { leader(p); p.process(t, 50, group, group, 777) }, false},
		"a bad address":  {peerHeader, []string{mine, good, "   0: 0100007F:ZZZZ 0100007F:0001 01 0:0 0:0 0 1000 0 777 1"}, func(p fakeProc) { leader(p); p.process(t, 50, group, group, 777) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := newFakeProc(t)
			p.table(t, tc.header, tc.lines...)
			tc.procs(p)
			err := routePeers{proc: p.root, uid: uid}.authorize(accepted, group)
			if (err == nil) != tc.ok {
				t.Errorf("err = %v, want ok %v", err, tc.ok)
			}
		})
	}
	t.Run("no table", func(t *testing.T) {
		p := newFakeProc(t)
		if err := (routePeers{proc: p.root, uid: uid}).authorize(accepted, group); err == nil {
			t.Error("accepted with no table")
		}
	})
}

func TestRoutePeersLookupOnTheRealProc(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	script := `exec 3<>/dev/tcp/127.0.0.1/` + strconv.Itoa(ln.Addr().(*net.TCPAddr).Port) + `; read -t 20 _`
	cmd := exec.Command("bash", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Skipf("no bash: %v", err)
	}
	t.Cleanup(func() { stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	_ = ln.(*net.TCPListener).SetDeadline(time.Now().Add(10 * time.Second))
	conn, err := ln.Accept()
	if err != nil {
		t.Fatalf("the client never connected: %v", err)
	}
	defer conn.Close()
	accepted := conn.(*net.TCPConn)
	peers := routePeers{proc: "/proc", uid: os.Getuid()}
	group := cmd.Process.Pid
	if err := peers.authorize(accepted, group); err != nil {
		t.Fatalf("a client in its own session: %v", err)
	}
	if err := peers.authorize(accepted, group+1); err == nil {
		t.Error("accepted for another group")
	}
	if err := (routePeers{proc: "/proc", uid: os.Getuid() + 1}).authorize(accepted, group); err == nil {
		t.Error("accepted for another uid")
	}
	if err := peers.authorize(accepted, syscall.Getpgrp()); err == nil {
		t.Error("accepted in our own group, which doesn't hold the socket")
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	waitUntil(t, func() bool { return peers.authorize(accepted, group) != nil })
}

func TestRouteSelfTestFailsWhenItCannotTell(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	empty := newFakeProc(t)
	empty.table(t, peerHeader)
	blind := newRouteServer("/none", secretBytes(1), routePeers{proc: empty.root, uid: os.Getuid()}, syscall.Getpgrp())
	if err := blind.selfTest(ln); !errors.Is(err, errRoutePeer) {
		t.Errorf("a self-test that can't see its own socket: %v", err)
	}
}

func TestRouteIdleConnectionsAreClosed(t *testing.T) {
	t.Run("nothing moves", func(t *testing.T) {
		home := newFakeHome(t, homewire.StatusOK)
		_, addr := routeTo(t, home, allowAll, func(s *routeServer) { s.idle = 200 * time.Millisecond })
		conn, up := establish(t, addr, home)
		start := time.Now()
		one := make([]byte, 1)
		if _, err := conn.Read(one); err == nil || time.Since(start) > 5*time.Second {
			t.Errorf("the browser side: %v after %s", err, time.Since(start))
		}
		_ = up.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := up.Read(one); err == nil {
			t.Error("the upstream side stayed open")
		}
	})
	t.Run("a reader that stopped reading", func(t *testing.T) {
		home := newFakeHome(t, homewire.StatusOK)
		_, addr := routeTo(t, home, allowAll, func(s *routeServer) { s.idle = 300 * time.Millisecond })
		_, up := establish(t, addr, home)
		_ = up.SetWriteDeadline(time.Now().Add(15 * time.Second))
		chunk := make([]byte, 1<<20)
		var werr error
		start := time.Now()
		for range 512 {
			if _, werr = up.Write(chunk); werr != nil {
				break
			}
		}
		if werr == nil || time.Since(start) > 3*time.Second {
			t.Errorf("the relay took data from a browser that wasn't reading for %s: %v", time.Since(start), werr)
		}
	})
}

func TestRouteTrafficInOneDirectionKeepsAConnectionOpen(t *testing.T) {
	home := newFakeHome(t, homewire.StatusOK)
	_, addr := routeTo(t, home, allowAll, func(s *routeServer) { s.idle = 300 * time.Millisecond })
	conn, up := establish(t, addr, home)
	for i := range 12 {
		if _, err := up.Write([]byte{byte(i)}); err != nil {
			t.Fatalf("the upstream write %d: %v", i, err)
		}
		one := make([]byte, 1)
		if _, err := io.ReadFull(conn, one); err != nil || one[0] != byte(i) {
			t.Fatalf("byte %d: %v", i, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestParseAuthority(t *testing.T) {
	for in, want := range map[string]string{
		"example.com:443":    "example.com:443",
		"[::1]:80":           "::1:80",
		"10.0.0.1:8080":      "10.0.0.1:8080",
		"a_b.example-x:1":    "a_b.example-x:1",
		"[::ffff:1.2.3.4]:9": "::ffff:1.2.3.4:9",
	} {
		host, port, ok := parseAuthority(in)
		if !ok || host+":"+strconv.Itoa(port) != want {
			t.Errorf("%s: %q %d %v", in, host, port, ok)
		}
	}
	for _, in := range []string{
		"[fe80::1%eth0]:443", "example.com:0", "example.com:65536", "example.com:-1", "example.com:+1", ":443", "example.com",
		strings.Repeat("a", 254) + ":443", "exa mple.com:443", "user@example.com:443", "example.com:443/x",
	} {
		if host, port, ok := parseAuthority(in); ok {
			t.Errorf("%q was taken as %q %d", in, host, port)
		}
	}
}

func TestRouteRequestIsDecodedStrictly(t *testing.T) {
	secret := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, homewire.SecretSize))
	good := `{"socket":"/run/x/home.sock","secret":"` + secret + `"}`
	socket, key, err := decodeRouteRequest([]byte(good))
	if err != nil || socket != "/run/x/home.sock" || key != secretBytes(7) {
		t.Fatalf("a good request: %q %v", socket, err)
	}
	for name, line := range map[string]string{
		"an unknown field":    `{"socket":"/run/x/home.sock","secret":"` + secret + `","also":1}`,
		"a second value":      good + ` {}`,
		"not json":            `nope`,
		"a relative socket":   `{"socket":"home.sock","secret":"` + secret + `"}`,
		"a long socket":       `{"socket":"/` + strings.Repeat("a", 200) + `","secret":"` + secret + `"}`,
		"a short secret":      `{"socket":"/run/x/home.sock","secret":"` + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 31)) + `"}`,
		"a long secret":       `{"socket":"/run/x/home.sock","secret":"` + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 33)) + `"}`,
		"padding that is off": `{"socket":"/run/x/home.sock","secret":"` + strings.TrimSuffix(secret, "=") + `"}`,
		"non-canonical bits":  `{"socket":"/run/x/home.sock","secret":"` + secret[:len(secret)-2] + `B="}`,
	} {
		if _, _, err := decodeRouteRequest([]byte(line)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Len()
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type failingAuthorizer struct{}

func (failingAuthorizer) authorize(*net.TCPConn, int) error { return errRoutePeer }

func TestRouteConfirmsOnlyAfterItCanTellWhoConnectsAndKnowsTheGroup(t *testing.T) {
	for name, tc := range map[string]struct {
		peers routeAuthorizer
		group string
		ack   bool
	}{
		"blind":         {failingAuthorizer{}, "4000\n", false},
		"no group":      {allowAll, "", false},
		"a text group":  {allowAll, "chromium\n", false},
		"the group one": {allowAll, "1\n", false},
		"a good group":  {allowAll, "4000\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			ln, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			ack := &lockedBuffer{}
			srv := newRouteServer("/none", secretBytes(1), tc.peers, 1)
			done := make(chan error, 1)
			go func() { done <- srv.run(ln, strings.NewReader(tc.group), ack) }()
			if !tc.ack {
				if err := <-done; err == nil || ack.Len() != 0 {
					t.Errorf("run: %v, ack %q", err, ack.String())
				}
				return
			}
			waitUntil(t, func() bool { return ack.Len() > 0 })
			_ = ln.Close()
			if err := <-done; err != nil || ack.String() != "ok\n" || srv.group != 4000 {
				t.Errorf("run: %v, ack %q, group %d", err, ack.String(), srv.group)
			}
		})
	}
}

func TestRouteProcInspectionHasABudget(t *testing.T) {
	p := newFakeProc(t)
	p.process(t, 4000, 4000, 4000)
	p.process(t, 50, 4000, 4000, 777)
	peers := routePeers{proc: p.root, uid: 1000}
	if err := peers.heldOnlyBy(777, 4000, time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("within the budget: %v", err)
	}
	if err := peers.heldOnlyBy(777, 4000, time.Now().Add(-time.Second)); err == nil {
		t.Error("an inspection that ran out of its budget accepted")
	}
}

func TestRouteProcInspectionStopsPartWayThroughALargeWalk(t *testing.T) {
	p := newFakeProc(t)
	p.process(t, 4000, 4000, 4000)
	for pid := 5000; pid < 8000; pid++ {
		p.process(t, pid, 4000, 4000, 1, 2, 3, 4, 5, 6, 7, 8)
	}
	p.process(t, 9000, 4000, 4000, 777)
	fifo := filepath.Join(p.root, "9000", "stat")
	if err := os.Remove(fifo); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	release := func() {
		if f, err := os.OpenFile(fifo, os.O_RDWR, 0); err == nil {
			f.Close()
		}
	}
	t.Cleanup(release)
	done := make(chan error, 1)
	go func() {
		done <- routePeers{proc: p.root, uid: 1000}.heldOnlyBy(777, 4000, time.Now().Add(time.Millisecond))
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a walk that outlived its budget accepted")
		}
	case <-time.After(3 * time.Second):
		release()
		t.Error("the walk went on to the last process after its budget ran out")
	}
}

func TestRouteClosesTheUpstreamWhenTheBrowserResets(t *testing.T) {
	home := newFakeHome(t, homewire.StatusOK)
	_, addr := routeTo(t, home, allowAll)
	conn, up := establish(t, addr, home)
	_, _ = conn.Write([]byte("hello"))
	_ = conn.(*net.TCPConn).SetLinger(0)
	conn.Close()
	_ = up.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 64)
	for {
		if _, err := up.Read(buf); err != nil {
			if ne := (net.Error)(nil); errors.As(err, &ne) && ne.Timeout() {
				t.Error("the upstream stayed open after the browser reset")
			}
			return
		}
	}
}

func TestTheRelaysInputIsASocketThatProcCannotReopen(t *testing.T) {
	parent, child, err := socketPair()
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	defer child.Close()
	for _, f := range []*os.File{parent, child} {
		if _, err := os.Open(fmt.Sprintf("/proc/self/fd/%d", f.Fd())); !errors.Is(err, syscall.ENXIO) {
			t.Errorf("a person's command could reopen the input through /proc: %v", err)
		}
	}
	if _, err := parent.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1)
	if _, err := child.Read(b); err != nil || b[0] != 'x' {
		t.Errorf("the two ends don't talk: %v", err)
	}
}
